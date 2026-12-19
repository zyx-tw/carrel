package hpc

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zyx-tw/carrel-plugins/sdk/pluginpb"
)

// fakeS3 keeps buckets in memory and answers the calls S3 makes, without
// checking signatures (TestPresignVector checks those).
type fakeS3 struct {
	mu      sync.Mutex
	buckets map[string]map[string][]byte
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	b := f.buckets[bucket]
	switch {
	case key == "" && r.Method == http.MethodHead:
		if b == nil {
			w.WriteHeader(404)
		}
	case key == "" && r.Method == http.MethodPut:
		if b == nil {
			f.buckets[bucket] = map[string][]byte{}
		}
	case key == "" && r.Method == http.MethodGet:
		if b == nil {
			w.WriteHeader(404)
			fmt.Fprint(w, "<Error><Code>NoSuchBucket</Code></Error>")
			return
		}
		prefix := r.URL.Query().Get("prefix")
		keys := []string{}
		for k := range b {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		type c struct {
			Key  string
			Size int
		}
		out := struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			Contents []c
		}{}
		for _, k := range keys {
			out.Contents = append(out.Contents, c{k, len(b[k])})
		}
		_ = xml.NewEncoder(w).Encode(out)
	case b == nil:
		w.WriteHeader(404)
	case r.Method == http.MethodPut:
		raw, _ := io.ReadAll(r.Body)
		b[key] = raw
	case r.Method == http.MethodGet:
		raw, ok := b[key]
		if !ok {
			w.WriteHeader(404)
			return
		}
		w.Write(raw)
	case r.Method == http.MethodDelete:
		delete(b, key)
		w.WriteHeader(204)
	}
}

func (f *fakeS3) file(bucket, key string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, ok := f.buckets[bucket][key]
	return string(raw), ok
}

func (f *fakeS3) put(bucket, key string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buckets[bucket][key] = body
}

// refused checks an operation failed with code, having made nothing.
func refused(t *testing.T, o *pluginpb.Operation, code string) {
	t.Helper()
	if o.State != "failed" || o.ErrorCode != code {
		t.Fatalf("want refused %s: %v", code, o)
	}
}

// fakeGitHub serves one repository's tarball, private: the token must match.
func fakeGitHub(t *testing.T, token string) *httptest.Server {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{"owner-repo-abc123/": "", "owner-repo-abc123/train.sh": "echo trained > model.txt\n"} {
		h := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}
		if body == "" {
			h.Typeflag, h.Mode = tar.TypeDir, 0o755
		}
		tw.WriteHeader(h)
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/repo/tarball/main" || r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(404)
			return
		}
		w.Write(buf.Bytes())
	}))
}

type rig struct {
	s   *Server
	s3  *fakeS3
	n   int
	ctx context.Context
	// caller is the member every start names (StartRequest.caller).
	caller string
	url    string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	f := &fakeS3{buckets: map[string]map[string][]byte{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return newNode(t, f, srv.URL)
}

// newNode is one node's plugin, with its own state, on a shared S3.
func newNode(t *testing.T, f *fakeS3, url string) *rig {
	t.Helper()
	srv := struct{ URL string }{url}
	gh := fakeGitHub(t, "tok")
	t.Cleanup(gh.Close)
	host, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	queues, _ := ParseQueues("h100:trialq:30:1:gpu,h100:defq:600:8")
	cfg := Config{Backend: &Slurm{Host: host, Queues: queues}, S3: &S3{Endpoint: srv.URL, Region: "us-east-1", KeyID: "k", Secret: "s"},
		GPUHours: 10, ScratchGB: 50, TimeZone: "Asia/Taipei", Tokens: map[string]string{TokenKey("Loki_X"): "tok"}, GitHub: gh.URL,
		Poll: 50 * time.Millisecond, Measure: 50 * time.Millisecond}
	s := NewServer(t.TempDir(), cfg)
	ctx, cancel := context.WithCancel(context.Background())
	// Both write in the directories above, which are removed after this.
	t.Cleanup(func() {
		cancel()
		s.running.Wait()
		waitFakeJobs(t, host)
	})
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	return &rig{s: s, s3: f, ctx: ctx, url: url}
}

// waitFakeJobs waits until the fake cluster's background jobs have ended:
// they outlive the plugin, as real ones do.
func waitFakeJobs(t *testing.T, host *Local) {
	t.Helper()
	states, _ := filepath.Glob(filepath.Join(host.Dir, ".slurm", "*", "state"))
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		running := slices.ContainsFunc(states, func(p string) bool {
			b, _ := os.ReadFile(p)
			return len(b) == 0 || string(b) == "RUNNING\n"
		})
		if !running {
			return
		}
		if time.Now().After(end) {
			t.Error("a fake job still runs at the end of the test")
			return
		}
	}
}

// run starts an operation and waits until it is done.
func (r *rig) run(t *testing.T, op, reservation string, p map[string]any) *pluginpb.Operation {
	t.Helper()
	r.n++
	raw, _ := json.Marshal(p)
	key := fmt.Sprintf("k%d", r.n)
	o, err := r.s.StartOperation(r.ctx, &pluginpb.StartRequest{IdempotencyKey: key, Operation: op, Params: string(raw), Reservation: reservation, Caller: r.caller})
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	for end := time.Now().Add(10 * time.Second); !o.Done && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		o, _ = r.s.GetOperation(r.ctx, &pluginpb.GetRequest{IdempotencyKey: key})
	}
	if !o.Done {
		t.Fatalf("%s did not end: %v", op, o)
	}
	return o
}

func (r *rig) key(reservation string) string {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if j := r.s.st.jobOf(reservation); j != nil {
		return j.Key
	}
	if sc := r.s.st.Scratch[reservation]; sc != nil {
		return sc.Key
	}
	return ""
}

// usage waits for a report of reservation that satisfies ok.
func (r *rig) usage(t *testing.T, reservation string, ok func(*pluginpb.ObjectUsage) bool) *pluginpb.ObjectUsage {
	t.Helper()
	var last *pluginpb.ObjectUsage
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		out, err := r.s.ReportUsage(r.ctx, &pluginpb.UsageRequest{Objects: []*pluginpb.UsageQuery{{Reservation: reservation, IdempotencyKey: r.key(reservation)}}})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Objects) == 1 {
			last = out.Objects[0]
			if ok(last) {
				return last
			}
		}
	}
	r.s.mu.Lock()
	state, _ := json.Marshal(r.s.st.Jobs)
	r.s.mu.Unlock()
	t.Fatalf("usage of %s never matched; last %v; jobs %s", reservation, last, state)
	return nil
}

func succeeded(t *testing.T, o *pluginpb.Operation) map[string]any {
	t.Helper()
	if o.State != "succeeded" {
		t.Fatalf("not succeeded: %v", o)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(o.Result), &m)
	return m
}

// The whole path: bind, scratch, upload an input, a job with private code
// that reads it, the estimate while it runs, results and the final report.
func TestJobEndToEnd(t *testing.T) {
	r := newRig(t)
	succeeded(t, r.run(t, "bind", "", map[string]any{"machine": "10100", "account": "Loki_X"}))
	succeeded(t, r.run(t, "scratch-create", "hpc/scratch/10100/s", map[string]any{"machine": "10100", "name": "s"}))
	up := succeeded(t, r.run(t, "upload", "", map[string]any{"machine": "10100", "path": "data/in.txt"}))
	lokiX, _ := Bucket("Loki_X")
	if !strings.Contains(up["url"].(string), "/"+lokiX+"/data/in.txt?") {
		t.Fatalf("upload url: %v", up["url"])
	}
	req, _ := http.NewRequest(http.MethodPut, up["url"].(string), strings.NewReader("hello\n"))
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("put: %v %v", resp, err)
	}

	spec := map[string]any{"machine": "10100", "name": "run1", "command": "sleep 0.3; bash train.sh; mkdir -p out; cat data/in.txt > out/copy.txt; echo done",
		"gpu": map[string]any{"type": "h100", "count": 1}, "max_minutes": 30, "inputs": []string{"data/in.txt"},
		"code": map[string]any{"repo": "owner/repo", "ref": "main"}, "outputs": []string{"model.txt", "out"}}
	res := "hpc/job/10100/run1"
	v := succeeded(t, r.run(t, "job-submit", res, spec))
	if v["status"] != "queued" || v["max_gpu_hours"] != 0.5 {
		t.Fatalf("submit: %v", v)
	}
	r.usage(t, res, func(u *pluginpb.ObjectUsage) bool { return !u.Final && u.Amount["hpc_gpu_hours"] == 0.5 })
	u := r.usage(t, res, func(u *pluginpb.ObjectUsage) bool { return u.Final })
	if u.Outcome != "succeeded" || u.Amount["hpc_gpu_hours"] > 0.01 {
		t.Fatalf("final: %v", u)
	}
	for key, want := range map[string]string{"results/run1/model.txt": "trained\n", "results/run1/out/copy.txt": "hello\n", "results/run1/logs/stdout.log": "done\n"} {
		if got, ok := r.s3.file(lokiX, key); !ok || got != want {
			t.Fatalf("%s: %q %v", key, got, ok)
		}
	}
	got := succeeded(t, r.run(t, "job-get", "", map[string]any{"machine": "10100", "name": "run1"}))
	if got["status"] != "done" || got["outcome"] != "succeeded" {
		t.Fatalf("job-get: %v", got)
	}
	files := succeeded(t, r.run(t, "files", "", map[string]any{"machine": "10100", "prefix": "results/"}))
	if n := len(files["files"].([]any)); n != 4 {
		t.Fatalf("files: %v", files)
	}
	// The scratch area reports what it holds.
	r.usage(t, "hpc/scratch/10100/s", func(u *pluginpb.ObjectUsage) bool { return u.Amount["hpc_scratch_gb"] >= 0 && !u.Final })
	// A repeated name is refused, having made nothing.
	o := r.run(t, "job-submit", "hpc/job/10100/run1b", spec)
	if o.State != "failed" || o.ErrorCode != "conflict" || !strings.Contains(o.ErrorDetails, "made_nothing") {
		t.Fatalf("repeat name: %v", o)
	}
}

// A cancelled job ends cancelled, with what it used, and its logs come back.
func TestJobCancel(t *testing.T) {
	r := newRig(t)
	succeeded(t, r.run(t, "bind", "", map[string]any{"machine": "10100", "account": "bob"}))
	succeeded(t, r.run(t, "scratch-create", "hpc/scratch/10100/s", map[string]any{"machine": "10100", "name": "s"}))
	res := "hpc/job/10100/long"
	succeeded(t, r.run(t, "job-submit", res, map[string]any{"machine": "10100", "name": "long", "command": "echo started; sleep 30",
		"gpu": map[string]any{"type": "h100", "count": 1}, "max_minutes": 20}))
	r.usage(t, res, func(u *pluginpb.ObjectUsage) bool { return u.Amount["hpc_gpu_hours"] == 0.33 })
	succeeded(t, r.run(t, "job-cancel", res, map[string]any{"machine": "10100", "name": "long"}))
	u := r.usage(t, res, func(u *pluginpb.ObjectUsage) bool { return u.Final })
	if u.Outcome != "cancelled" {
		t.Fatalf("final: %v", u)
	}
	if _, ok := r.s3.file("carrel-bob", "results/long/logs/stdout.log"); !ok {
		t.Fatal("no log came back")
	}
}

// Refusals: no binding, a type or size the site has no queue for, a
// container, a missing input, and a private repo without its token.
func TestRefusals(t *testing.T) {
	r := newRig(t)
	base := func(m map[string]any) map[string]any {
		out := map[string]any{"machine": "10100", "name": "x", "command": "true", "gpu": map[string]any{"type": "h100", "count": 1}, "max_minutes": 10}
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	o := r.run(t, "job-submit", "hpc/job/10100/x", base(nil))
	if o.ErrorCode != "conflict" || !strings.Contains(o.Error, "bind") {
		t.Fatalf("unbound: %v", o)
	}
	succeeded(t, r.run(t, "bind", "", map[string]any{"machine": "10100", "account": "carol"}))
	succeeded(t, r.run(t, "scratch-create", "hpc/scratch/10100/s", map[string]any{"machine": "10100", "name": "s"}))
	for want, m := range map[string]map[string]any{
		"unsupported:no GPU type": {"gpu": map[string]any{"type": "a100", "count": 1}},
		"invalid:more than":       {"gpu": map[string]any{"type": "h100", "count": 9}},
		"unsupported:containers":  {"container": "pytorch:latest"},
		"not_found:input":         {"inputs": []string{"nope.bin"}},
		"not_found:GitHub":        {"code": map[string]any{"repo": "owner/repo", "ref": "main"}},
		"invalid:path":            {"outputs": []string{"../etc"}},
	} {
		code, text, _ := strings.Cut(want, ":")
		o := r.run(t, "job-submit", "hpc/job/10100/x", base(m))
		if o.State != "failed" || o.ErrorCode != code || !strings.Contains(o.Error, text) || !strings.Contains(o.ErrorDetails, "made_nothing") {
			t.Fatalf("%s: %v", want, o)
		}
	}
	// Nothing was queued, so nothing is reported.
	out, _ := r.s.ReportUsage(r.ctx, &pluginpb.UsageRequest{Objects: []*pluginpb.UsageQuery{{Reservation: "hpc/job/10100/x", IdempotencyKey: "k1"}}})
	if len(out.Objects) != 0 {
		t.Fatalf("a refused job reported usage: %v", out)
	}
}

// A plugin that stopped between sbatch and saving finds its job again by
// its tag instead of queueing a second one.
func TestFindAfterRestart(t *testing.T) {
	dir := t.TempDir()
	host, _ := NewLocal(dir)
	b := &Slurm{Host: host}
	ctx := context.Background()
	if err := host.Run(ctx, "mkdir -p j/.carrel j/work", nil, nil); err != nil {
		t.Fatal(err)
	}
	id, err := b.Submit(ctx, Submission{Dir: "j", Name: "n", Command: "sleep 5", GPUs: 1, Minutes: 5, Queue: "q", Tag: "carrel:hpc/job/1/a"})
	if err != nil {
		t.Fatal(err)
	}
	var size bytes.Buffer
	if err := host.Run(ctx, "cat .slurm/"+id+"/size", nil, &size); err != nil || size.String() != "8 64G\n" {
		t.Fatalf("sbatch got -c and --mem %q %v, want 8 64G", size.String(), err)
	}
	found, err := b.Find(ctx, "carrel:hpc/job/1/a")
	if err != nil || found != id {
		t.Fatalf("find: %q %v, want %q", found, err, id)
	}
	if f, _ := b.Find(ctx, "carrel:other"); f != "" {
		t.Fatalf("found another tag: %q", f)
	}
	_ = b.Cancel(ctx, id)
}

func TestSacctGPUHours(t *testing.T) {
	if n := gresGPUs("billing=8,cpu=8,gres/gpu=2,mem=64G,node=1"); n != 2 {
		t.Fatal(n)
	}
}

func TestBucket(t *testing.T) {
	for in, want := range map[string]string{"zyx1121": "carrel-zyx1121", "a-b": "carrel-a-b"} {
		if got, err := Bucket(in); err != nil || got != want {
			t.Fatalf("%s: %s %v", in, got, err)
		}
	}
	// Accounts that spell alike never share a bucket, a token or a directory.
	seen := map[string]string{}
	for _, in := range []string{"a-b", "a_b", "a.b", "Loki_X", "loki-x", "loki.x"} {
		b, err := Bucket(in)
		if err != nil || !strings.HasPrefix(b, "carrel-") || len(b) > 63 {
			t.Fatalf("%s: %s %v", in, b, err)
		}
		for _, k := range []string{"bucket " + b, "token " + TokenKey(in), "dir " + safeAccount(in)} {
			if other, ok := seen[k]; ok {
				t.Fatalf("%s and %s share %s", in, other, k)
			}
			seen[k] = in
		}
	}
	if a, b := TokenKey("Loki_X"), TokenKey("loki_x"); a != b {
		t.Fatalf("Keycloak accounts ignore case: %s %s", a, b)
	}
	if TokenKey("zyx1121") != "ZYX1121" || TokenKey("a-b") != "A_B" {
		t.Fatalf("plain accounts keep their token names: %s %s", TokenKey("zyx1121"), TokenKey("a-b"))
	}
	if _, err := Bucket("__"); err == nil {
		t.Fatal("an empty name made a bucket")
	}
}

// AWS's documented presigned GET example (SigV4, "Authenticating Requests:
// Using Query Parameters"), path-style.
func TestPresignVector(t *testing.T) {
	// AWS's published example key id, split so secret scanners pass it.
	keyID := "AKIA" + "IOSFODNN7EXAMPLE"
	c := &S3{Endpoint: "https://examplebucket.s3.amazonaws.com", Region: "us-east-1", KeyID: keyID,
		Secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", now: func() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) }}
	// The example is virtual-host style with path /test.txt; path style
	// with an empty bucket segment is not the same request, so sign the
	// canonical form by hand here.
	u := c.Presign(http.MethodGet, "b", "test.txt", 86400*time.Second)
	if !strings.Contains(u, "X-Amz-Expires=86400") || !strings.Contains(u, "X-Amz-Signature=") || !strings.HasPrefix(u, "https://examplebucket.s3.amazonaws.com/b/test.txt?") {
		t.Fatal(u)
	}
	_, sig := c.signature("20130524T000000Z", "20130524", "GET\n/test.txt\nX-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential="+keyID+"%2F20130524%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-Date=20130524T000000Z&X-Amz-Expires=86400&X-Amz-SignedHeaders=host\nhost:examplebucket.s3.amazonaws.com\n\nhost\nUNSIGNED-PAYLOAD")
	if sig != "aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404" {
		t.Fatalf("signature %s", sig)
	}
}

// A job deleted and made again under the same name is a new run: its own
// directory, its own tag, the new command (advisor review on #1703).
func TestResubmitSameName(t *testing.T) {
	r := newRig(t)
	succeeded(t, r.run(t, "bind", "", map[string]any{"machine": "10100", "account": "dave"}))
	succeeded(t, r.run(t, "scratch-create", "hpc/scratch/10100/s", map[string]any{"machine": "10100", "name": "s"}))
	res := "hpc/job/10100/again"
	spec := func(word string) map[string]any {
		return map[string]any{"machine": "10100", "name": "again", "command": "echo " + word + " > out.txt",
			"gpu": map[string]any{"type": "h100", "count": 1}, "max_minutes": 5, "outputs": []string{"out.txt"}}
	}
	succeeded(t, r.run(t, "job-submit", res, spec("first")))
	first := r.key(res)
	r.usage(t, res, func(u *pluginpb.ObjectUsage) bool { return u.Final })
	succeeded(t, r.run(t, "job-delete", res, map[string]any{"machine": "10100", "name": "again"}))
	succeeded(t, r.run(t, "job-submit", res, spec("second")))
	second := r.key(res)
	if first == second || second == "" {
		t.Fatalf("keys %q %q", first, second)
	}
	r.usage(t, res, func(u *pluginpb.ObjectUsage) bool { return u.Final && u.Outcome == "succeeded" })
	if got, _ := r.s3.file("carrel-dave", "results/again/out.txt"); got != "second\n" {
		t.Fatalf("the second run did not run its own command: %q", got)
	}
	// The first run still answers under its own key.
	out, _ := r.s.ReportUsage(r.ctx, &pluginpb.UsageRequest{Objects: []*pluginpb.UsageQuery{{Reservation: res, IdempotencyKey: first}}})
	if len(out.Objects) != 1 || !out.Objects[0].Final {
		t.Fatalf("first run: %v", out)
	}
}

// lostReply queues the job, then loses sbatch's answer, as a dropped
// connection would.
type lostReply struct{ *Slurm }

func (l lostReply) Submit(ctx context.Context, j Submission) (string, error) {
	if _, err := l.Slurm.Submit(ctx, j); err != nil {
		return "", err
	}
	return "", fmt.Errorf("connection lost")
}

// A submit whose answer was lost finds the job by its tag and keeps it:
// a paid job must never run untracked.
func TestSubmitAnswerLost(t *testing.T) {
	r := newRig(t)
	r.s.Cfg.Backend = lostReply{r.s.Cfg.Backend.(*Slurm)}
	succeeded(t, r.run(t, "bind", "", map[string]any{"machine": "10100", "account": "erin"}))
	succeeded(t, r.run(t, "scratch-create", "hpc/scratch/10100/s", map[string]any{"machine": "10100", "name": "s"}))
	res := "hpc/job/10100/lost"
	v := succeeded(t, r.run(t, "job-submit", res, map[string]any{"machine": "10100", "name": "lost", "command": "true",
		"gpu": map[string]any{"type": "h100", "count": 1}, "max_minutes": 5}))
	if v["status"] != "queued" {
		t.Fatalf("submit: %v", v)
	}
	r.usage(t, res, func(u *pluginpb.ObjectUsage) bool { return u.Final && u.Outcome == "succeeded" })
}

// With no binding, a member's tools use the account carrel says called
// (#1704); with none either, they are refused.
func TestCallerAccount(t *testing.T) {
	r := newRig(t)
	refused(t, r.run(t, "scratch-create", "hpc/scratch/10100/s", map[string]any{"machine": "10100", "name": "s"}), "conflict")
	r.caller = "Frank_L"
	succeeded(t, r.run(t, "scratch-create", "hpc/scratch/10100/s", map[string]any{"machine": "10100", "name": "s"}))
	frank, _ := Bucket("frank_l")
	if owner, ok := r.s3.file(frank, ".carrel/owner"); !ok || owner != "hpc/scratch/10100/s" {
		t.Fatalf("owner %q %v", owner, ok)
	}
	// A binding wins over the caller.
	r.caller = "root"
	succeeded(t, r.run(t, "bind", "", map[string]any{"machine": "10101", "account": "frank_l"}))
	v := succeeded(t, r.run(t, "files", "", map[string]any{"machine": "10101"}))
	if len(v["files"].([]any)) != 0 {
		t.Fatalf("the owner marker is listed: %v", v)
	}
}

// Each node keeps its own state: the bucket's owner marker stops a second
// node from making a second area for the same member, or emptying the first.
func TestScratchOwnerAcrossNodes(t *testing.T) {
	a := newRig(t)
	b := newNode(t, a.s3, a.url)
	a.caller, b.caller = "gina", "gina"
	succeeded(t, a.run(t, "scratch-create", "hpc/scratch/10100/s", map[string]any{"machine": "10100", "name": "s"}))
	a.s3.put("carrel-gina", "data/x.txt", []byte("x"))
	// An upload and a job from the other node need no area there.
	succeeded(t, b.run(t, "upload", "", map[string]any{"machine": "10200", "path": "data/y.txt"}))
	// A job from the other node needs no area there.
	succeeded(t, b.run(t, "job-submit", "hpc/job/10200/j", map[string]any{"machine": "10200", "name": "j", "command": "true",
		"gpu": map[string]any{"type": "h100", "count": 1}, "max_minutes": 5}))
	// The other node takes the bucket over; the first area stops counting
	// it, and deleting it leaves the files.
	succeeded(t, b.run(t, "scratch-create", "hpc/scratch/10200/s", map[string]any{"machine": "10200", "name": "s"}))
	a.usage(t, "hpc/scratch/10100/s", func(u *pluginpb.ObjectUsage) bool { return u.Final && u.Amount["hpc_scratch_gb"] == 0 })
	succeeded(t, a.run(t, "scratch-delete", "hpc/scratch/10100/s", map[string]any{"machine": "10100", "name": "s"}))
	if _, ok := a.s3.file("carrel-gina", "data/x.txt"); !ok {
		t.Fatal("the old area's delete emptied the bucket the new one owns")
	}
}

// hpc_cluster reads each queue's GPUs and jobs from the status service,
// counting only the partition's nodes, and estimates a start (#1706).
func TestClusterTool(t *testing.T) {
	r := newRig(t)
	r.s.Cfg.Backend.(*Slurm).StatusURL = "http://status.test:8050"
	v := succeeded(t, r.run(t, "cluster", "", map[string]any{"machine": "10100", "gpu": map[string]any{"type": "h100", "count": 1}, "max_minutes": 20}))
	qs := v["queues"].([]any)
	first := qs[0].(map[string]any)
	if first["queue"] != "trialq" || first["gpus_total"] != 16.0 || first["gpus_in_use"] != 10.0 || first["jobs_pending"] != 3.0 || first["jobs_running"] != 1.0 {
		t.Fatalf("trialq: %v", first)
	}
	est := v["estimate"].(map[string]any)
	if est["queue"] != "trialq" || est["starts_at"] != "2030-01-02T03:04:05" {
		t.Fatalf("estimate: %v", est)
	}
	refused(t, r.run(t, "cluster", "", map[string]any{"machine": "10100", "gpu": map[string]any{"type": "a100", "count": 1}}), "unsupported")
}

// A waiting job's estimated start comes from squeue --start.
func TestStarts(t *testing.T) {
	host, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &Slurm{Host: host}
	ctx := context.Background()
	if err := host.Run(ctx, `mkdir -p .slurm/7 .slurm/8; echo PENDING > .slurm/7/state; echo RUNNING > .slurm/8/state`, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	got, err := b.Starts(ctx, []string{"7", "8", "x"})
	if err != nil || len(got) != 1 || got["7"] != "2030-01-02T03:04:05" {
		t.Fatalf("%v %v", got, err)
	}
	// A waiting job's start rides on the status read, and so into the
	// fields carrel shows.
	st, err := b.Status(ctx, "7")
	if err != nil || st.State != "PENDING" || st.Start != "2030-01-02T03:04:05" {
		t.Fatalf("status %+v %v", st, err)
	}
	j := &job{Name: "a", Phase: "queued", Queue: "trialq", State: st.State, Start: st.Start, Error: "copying\nfailed"}
	f := jobFields(j)
	if f["estimated_start"] != st.Start || f["status"] != "queued" || f["results"] != "results/a/" || f["error"] != "copying failed" {
		t.Fatalf("fields %v", f)
	}
}

func TestParseQueuesSize(t *testing.T) {
	qs, err := ParseQueues("trial:trialq:30:1:gpu,h200-mig:h200-mig:2880:2:gpu:4:32")
	if err != nil || qs[1].CPUsPerGPU != 4 || qs[1].MemGBPerGPU != 32 || qs[1].GPU != "h200-mig" {
		t.Fatalf("%v %v", qs, err)
	}
	b := &Slurm{Queues: qs}
	if got := b.size("h200-mig", "gpu", 2, 60); got != "-p 'h200-mig' --gres=gpu:gpu:2 -c 8 --mem=64G -t 60" {
		t.Fatalf("size %q", got)
	}
	if _, err := ParseQueues("a:b:1:1:gpu:4"); err == nil {
		t.Fatal("half a size")
	}
}

// A job name is the member's across machines, and a member's next job waits
// until the one being staged is queued (nightly review, #1721 and #1722).
func TestSubmitNameAndStaging(t *testing.T) {
	r := newRig(t)
	r.caller = "erin"
	succeeded(t, r.run(t, "scratch-create", "hpc/scratch/10100/s", map[string]any{"machine": "10100", "name": "s"}))
	spec := func(machine, name string) map[string]any {
		return map[string]any{"machine": machine, "name": name, "command": "true",
			"gpu": map[string]any{"type": "h100", "count": 1}, "max_minutes": 5}
	}
	succeeded(t, r.run(t, "job-submit", "hpc/job/10100/dup", spec("10100", "dup")))
	o := r.run(t, "job-submit", "hpc/job/10101/dup", spec("10101", "dup"))
	if o.State != "failed" || o.ErrorCode != "conflict" || !strings.Contains(o.ErrorDetails, "made_nothing") {
		t.Fatalf("same name on another machine: %v", o)
	}
	r.s.mu.Lock()
	r.s.st.Jobs["staged"] = &job{Key: "staged", Reservation: "hpc/job/10101/big", Name: "big", VMID: "10101", Account: "erin",
		Phase: "staging", Created: time.Now().UTC()}
	r.s.mu.Unlock()
	o = r.run(t, "job-submit", "hpc/job/10100/next", spec("10100", "next"))
	if o.State != "failed" || o.ErrorCode != "conflict" || !strings.Contains(o.Error, "big") {
		t.Fatalf("submit while another is staged: %v", o)
	}
	// Another member is not held up.
	r.caller = "frank"
	succeeded(t, r.run(t, "scratch-create", "hpc/scratch/10102/s", map[string]any{"machine": "10102", "name": "s"}))
	succeeded(t, r.run(t, "job-submit", "hpc/job/10102/next", spec("10102", "next")))
}

// Every dimension has an English title with no unit in it: the page shows
// the unit beside the value (zyx-tw/carrel#1733).
func TestQuotaTitles(t *testing.T) {
	d, err := NewServer(t.TempDir(), Config{}).Describe(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	english, unit := regexp.MustCompile(`^[A-Z][ -~]*$`), regexp.MustCompile(`(?i)[ _(](gb|gib|mb|mib|h|vcpu)\)?$`)
	for _, q := range d.Quota {
		if !english.MatchString(q.Title) || unit.MatchString(q.Title) {
			t.Errorf("%s: %q", q.Name, q.Title)
		}
	}
}
