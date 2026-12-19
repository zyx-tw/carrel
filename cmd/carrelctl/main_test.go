package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zyx-tw/carrel-plugins/sdk/pluginpb"
	"github.com/zyx-tw/carrel/internal/carrel"
	"github.com/zyx-tw/carrel/plugins/backup"
	"github.com/zyx-tw/carrel/plugins/hpc"
	"github.com/zyx-tw/carrel/plugins/snapshot"
	"github.com/zyx-tw/carrel/plugins/tag"
)

// fakeSite is the sign-in and the tools of a site, with tokens that rotate.
type fakeSite struct {
	*httptest.Server
	mu              sync.Mutex
	access, refresh string
	renewals, polls atomic.Int32
	calls           []map[string]any
	lose            atomic.Bool
}

const fakeTools = `{"ok":true,"tools":[
 {"name":"whoami","description":"Who you are.","inputSchema":{"type":"object","properties":{}}},
 {"name":"machine_list","description":"List machines. More.","inputSchema":{"type":"object","properties":{"detail":{"enum":["full","summary"]}}},"output":{"list":"machines","columns":["name","state","created_at","gone"]}},
 {"name":"machine_create","description":"Create a machine.","inputSchema":{"type":"object","required":["name"],"properties":{"name":{"type":"string"},"memory_mb":{"type":"integer"},"nested_virt":{"type":"boolean"},"ssh_keys":{"type":"array","items":{"type":"string"}},"database":{"type":"object"},"idempotency_key":{"type":"string"},"wait_seconds":{"type":"integer"}}}},
 {"name":"operation_get","description":"Read one.","inputSchema":{"type":"object","properties":{"operation_id":{"type":"string"}}}}]}`

func newFakeSite(t *testing.T) *fakeSite {
	f := &fakeSite{}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, status int, v any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /oauth/register", func(w http.ResponseWriter, r *http.Request) { reply(w, 201, map[string]any{"client_id": "c1"}) })
	mux.HandleFunc("POST /oauth/revoke", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.access, f.refresh = "", ""
		reply(w, 200, map[string]any{})
	})
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.FormValue("grant_type") == "refresh_token" {
			if r.FormValue("refresh_token") != f.refresh || f.refresh == "" {
				reply(w, 400, map[string]any{"error": "invalid_grant"})
				return
			}
			f.renewals.Add(1)
		}
		f.access, f.refresh = randomText(), randomText()
		reply(w, 200, map[string]any{"access_token": f.access, "refresh_token": f.refresh, "expires_in": 900})
	})
	authorized := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			ok := f.access != "" && r.Header.Get("Authorization") == "Bearer "+f.access
			f.mu.Unlock()
			if !ok {
				reply(w, 401, map[string]any{"error": "invalid_token"})
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /v1/tools", authorized(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, fakeTools) }))
	mux.HandleFunc("POST /v1/tools/{name}", authorized(func(w http.ResponseWriter, r *http.Request) {
		args := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&args)
		f.mu.Lock()
		f.calls = append(f.calls, args)
		f.mu.Unlock()
		switch r.PathValue("name") {
		case "whoami":
			reply(w, 200, map[string]any{"ok": true, "username": "alice"})
		case "machine_list":
			reply(w, 200, map[string]any{"ok": true, "more": "detail=full lists all", "machines": []any{
				map[string]any{"name": "網站", "state": "running", "created_at": 1797396217}, map[string]any{"name": "a\x1b[31m", "state": "stopped"}}})
		case "machine_create":
			if f.lose.Swap(false) {
				panic(http.ErrAbortHandler)
			}
			if args["name"] == "bad" {
				reply(w, 409, map[string]any{"ok": false, "error": map[string]any{"code": "conflict", "message": "Taken", "error_id": "e1", "recovery": "revise_request"}})
				return
			}
			reply(w, 200, map[string]any{"ok": true, "operation": map[string]any{"id": args["name"], "state": "running", "done": false}})
		case "operation_get":
			if f.polls.Add(1)%2 == 1 { // not done at the first look
				reply(w, 200, map[string]any{"ok": true, "operations": []any{map[string]any{"id": args["operation_id"], "state": "running", "done": false}}})
				return
			}
			op := map[string]any{"id": args["operation_id"], "state": "succeeded", "done": true, "result": map[string]any{"ok": true, "webhook_secret": "once"}}
			if args["operation_id"] == "fails" {
				op = map[string]any{"id": "fails", "state": "failed", "done": true, "error": map[string]any{"code": "node_full", "message": "No room", "error_id": "e2"}}
			}
			reply(w, 200, map[string]any{"ok": true, "operations": []any{op}})
		}
	}))
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	t.Setenv("CARRELCTL_HOME", filepath.Join(t.TempDir(), "home"))
	t.Setenv("CARREL_SITE", "")
	openBrowser = func(address string) {
		u, _ := url.Parse(address)
		q := u.Query()
		go func() {
			// Another page may not finish the sign-in.
			if r, err := http.Get(q.Get("redirect_uri") + "?state=wrong&code=evil"); err == nil && r.StatusCode != 404 {
				t.Errorf("a wrong state: %d", r.StatusCode)
			}
			_, _ = http.Get(q.Get("redirect_uri") + "?" + url.Values{"state": {q.Get("state")}, "code": {"code1"}}.Encode())
		}()
	}
	return f
}

func ctl(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := run(args, &out, &errOut)
	return out.String(), errOut.String(), err
}

func signIn(t *testing.T, f *fakeSite) {
	t.Helper()
	out, _, err := ctl(t, "login", f.URL)
	if err != nil || !strings.Contains(out, "as alice") {
		t.Fatalf("login: %q %v", out, err)
	}
}

func TestRunsToolsAfterLogin(t *testing.T) {
	f := newFakeSite(t)
	signIn(t, f)
	dir := os.Getenv("CARRELCTL_HOME")
	files, _ := filepath.Glob(dir + "/*.site.json")
	if len(files) != 1 {
		t.Fatal(files)
	}
	if info, err := os.Stat(files[0]); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the sign-in is readable by others: %v %v", info.Mode(), err)
	}
	out, _, err := ctl(t, "machine_list")
	day := time.Unix(1797396217, 0).Format("2006-01-02 15:04")
	want := "NAME   STATE    CREATED AT\n網站   running  " + day + "\na[31m  stopped\n\nmore: detail=full lists all\n"
	if err != nil || out != want {
		t.Fatalf("table:\n%s\nwant:\n%s%v", out, want, err)
	}
	out, _, err = ctl(t, "machine_list", "--json")
	if err != nil || !strings.HasPrefix(out, `{"machines":[`) {
		t.Fatalf("json: %s %v", out, err)
	}
	out, progress, err := ctl(t, "machine_create", "--name", "web", "--memory-mb=2048", "--nested_virt", "--ssh_keys", "a", "--ssh_keys", "b", "--database", `{"engine":"pg"}`)
	if err != nil || out != "webhook_secret: once\n" || !strings.Contains(progress, "operation_get --operation_id web") {
		t.Fatalf("create: %q %q %v", out, progress, err)
	}
	sent := f.calls[len(f.calls)-3]
	if key, _ := sent["idempotency_key"].(string); !strings.HasPrefix(key, "carrelctl-") {
		t.Fatalf("no idempotency key: %v", sent)
	}
	delete(sent, "idempotency_key")
	if !reflect.DeepEqual(sent, map[string]any{"name": "web", "memory_mb": 2048.0, "nested_virt": true, "ssh_keys": []any{"a", "b"}, "database": map[string]any{"engine": "pg"}}) {
		t.Fatalf("sent %v", sent)
	}
	polls := f.polls.Load()
	if _, _, err = ctl(t, "machine_create", "--name", "web", "--wait_seconds", "0"); err != nil || f.polls.Load() != polls {
		t.Fatalf("wait_seconds 0 waited: %v", err)
	}
}

func TestFailuresSayWhyAndExit(t *testing.T) {
	f := newFakeSite(t)
	if _, _, err := ctl(t, "machine_list"); err == nil || !strings.Contains(err.Error(), "carrelctl login") {
		t.Fatalf("signed out: %v", err)
	}
	signIn(t, f)
	_, errOut, err := ctl(t, "machine_create", "--name", "bad")
	if !errors.Is(err, errRefused) || !strings.Contains(errOut, "Taken (conflict)") || !strings.Contains(errOut, "error_id: e1") || !strings.Contains(errOut, "recovery: revise_request") {
		t.Fatalf("refused: %q %v", errOut, err)
	}
	_, errOut, err = ctl(t, "machine_create", "--name", "fails")
	if !errors.Is(err, errRefused) || !strings.Contains(errOut, "No room (node_full)") || !strings.Contains(errOut, "error_id: e2") || !strings.Contains(errOut, "operation_id: fails") {
		t.Fatalf("failed work: %q %v", errOut, err)
	}
	for _, args := range [][]string{{"nope"}, {"machine_create"}, {"machine_create", "--nmae", "x"}, {"machine_create", "web"}, {"machine_create", "--name"},
		{"machine_create", "--name", "x", "--memory_mb", "lots"}, {"machine_create", "{"}, {"--json"}, {"login", "http://carrel.example.org"}} {
		var bad usageError
		if _, _, err := ctl(t, args...); !errors.As(err, &bad) {
			t.Errorf("%v: %v, want a usage error", args, err)
		}
	}
}

// A lost answer is asked for again with the same key, so work runs once.
func TestLostAnswerUsesTheSameKey(t *testing.T) {
	f := newFakeSite(t)
	signIn(t, f)
	if _, _, err := ctl(t, "tools"); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	f.lose.Store(true)
	if _, _, err := ctl(t, "machine_create", "--name", "web"); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) < 2 || f.calls[0]["idempotency_key"] != f.calls[1]["idempotency_key"] {
		t.Fatalf("%v", f.calls)
	}
}

// Many commands at once renew an ended token once, and all of them work.
func TestParallelCommandsRenewOnce(t *testing.T) {
	f := newFakeSite(t)
	signIn(t, f)
	if _, _, err := ctl(t, "tools"); err != nil {
		t.Fatal(err)
	}
	s, _ := currentSite()
	s.Expires = time.Now().Add(-time.Minute)
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := ctl(t, "machine_list"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := f.renewals.Load(); n != 1 {
		t.Fatalf("%d renewals", n)
	}
	// The site may end a token early: one renewal, then the command works.
	f.mu.Lock()
	f.access = "replaced"
	f.mu.Unlock()
	if _, _, err := ctl(t, "machine_list"); err != nil || f.renewals.Load() != 2 {
		t.Fatalf("after a 401: %v, %d renewals", err, f.renewals.Load())
	}
	if out, _, err := ctl(t, "logout"); err != nil || f.refresh != "" {
		t.Fatalf("logout: %q %v", out, err)
	}
	if left, _ := filepath.Glob(os.Getenv("CARRELCTL_HOME") + "/*"); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestPastedAddressSignsIn(t *testing.T) {
	answers := make(chan url.Values, 1)
	var notes bytes.Buffer
	pasted(strings.NewReader("\nhello\nhttp://127.0.0.1:1/callback?code=x&state=other\nhttp://127.0.0.1:1/callback?code=abc&state=s1\n"), "s1", answers, &notes)
	if got := <-answers; got.Get("code") != "abc" || strings.Count(notes.String(), "not the address") != 2 {
		t.Fatalf("%v %s", got, &notes)
	}
}

func TestCompletionReadsOnlyWhatIsKept(t *testing.T) {
	f := newFakeSite(t)
	signIn(t, f)
	if _, _, err := ctl(t, "tools"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	for _, tc := range []struct{ words, want string }{
		{"machine_", "machine_create\nmachine_list\n"}, {"lo", "login\nlogout\n"}, {"machine_create --na", "--name\n"},
		{"machine_list --detail f", "full\n"}, {"completion z", "zsh\n"},
	} {
		if out, _, _ := ctl(t, append([]string{"__complete"}, strings.Split(tc.words, " ")...)...); out != tc.want {
			t.Errorf("%q: %q, want %q", tc.words, out, tc.want)
		}
	}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		out, _, err := ctl(t, "completion", shell)
		if err != nil || out == "" {
			t.Fatal(shell, err)
		}
		if path, err := exec.LookPath(shell); err == nil {
			c := exec.Command(path, "-n")
			c.Stdin = strings.NewReader(out)
			if b, err := c.CombinedOutput(); err != nil {
				t.Errorf("%s does not read its completion: %v %s", shell, err, b)
			}
		}
	}
}

// Every argument of every core and plugin tool is a flag this program can read, so the
// command line lacks nothing a tool takes.
func TestEveryArgumentIsAFlag(t *testing.T) {
	samples := map[string]string{"string": "x", "integer": "1", "number": "1.5", "boolean": "true", "array": "[]", "object": "{}", "": "x"}
	body, err := json.Marshal(carrel.Contract["tools"])
	if err != nil {
		t.Fatal(err)
	}
	var tools []tool
	if err := json.Unmarshal(body, &tools); err != nil || len(tools) < 100 {
		t.Fatalf("%d tools: %v", len(tools), err)
	}
	hpcTools, err := (&hpc.Server{}).Describe(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*pluginpb.DescribeResponse{backup.Describe(), hpcTools, snapshot.Describe(), tag.Describe()} {
		for _, op := range p.Operations {
			tl := tool{Name: p.Name + "_" + op.Name}
			if err := json.Unmarshal([]byte(op.ParamsSchema), &tl.InputSchema); err != nil {
				t.Fatal(tl.Name, err)
			}
			tools = append(tools, tl)
		}
	}
	for _, tl := range tools {
		for name, p := range tl.InputSchema.Properties {
			if name == "json" || name == "help" || strings.HasPrefix(name, "-") {
				t.Errorf("%s: the argument %s is an option of carrelctl", tl.Name, name)
			}
			kind := ""
			if kinds := p.kinds(); len(kinds) > 0 {
				kind = kinds[0]
			}
			sample, ok := samples[kind]
			if !ok {
				t.Errorf("%s --%s: carrelctl does not know the type %q", tl.Name, name, kind)
			}
			bare := tl
			bare.InputSchema.Required = nil
			got, _, err := parseArgs(bare, []string{"--" + name, sample})
			if err != nil || got[name] == nil {
				t.Errorf("%s --%s %s: %v %v", tl.Name, name, sample, got, err)
			}
		}
	}
}

func TestListsOfAnOlderSiteAreTables(t *testing.T) {
	var out bytes.Buffer
	rows := []any{map[string]any{"size": json.Number("3"), "name": "a", "more": map[string]any{"x": "y"}}, map[string]any{"name": "b"}}
	render(&out, tool{Name: "hpc_job-list"}, map[string]any{"ok": true, "runs": rows})
	render(&out, tool{Name: "tag_list"}, map[string]any{"ok": true, "tags": []any{}})
	render(&out, tool{Name: "app_get"}, map[string]any{"ok": true, "releases": []any{}})
	if want := "NAME  SIZE\na     3\nb\nNo tags.\nreleases: none\n"; out.String() != want {
		t.Fatalf("%q, want %q", &out, want)
	}
}
