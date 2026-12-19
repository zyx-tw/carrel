// Package hpc is the HPC plugin (#1701): a member's agent hands carrel a job
// ("run this, tell me when it is done") and hears of it again through the
// plugin.object.final event. The member never sees the cluster or the
// storage behind it.
//
// A job is an object of kind "job" on the member's machine. The plugin
// copies its inputs from the member's scratch area to the cluster, queues it
// on a Backend (Slurm first), watches it, copies its outputs back to the
// scratch area under results/<job>/ and then reports it final with what it
// really used. Until then it counts the most it can use.
//
// The scratch area is an S3 bucket per member, carrel-<account>. The member
// reads and writes it through presigned URLs; the S3 key stays in this
// process. Plugin operations do not see the caller, so an admin binds a
// machine to the member's account first (bind).
package hpc

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/zyx-tw/carrel-plugins/sdk/durable"
	"github.com/zyx-tw/carrel-plugins/sdk/pluginpb"
)

// Version is the plugin's version; the build may set it.
var Version = "0.1.0"

// Contract is the contract revision the plugin speaks.
const Contract = 2

// Config is the plugin's settings, from its environment file.
type Config struct {
	Backend Backend
	S3      *S3
	// Root is the directory under the cluster account's home the plugin
	// writes in; nothing else is touched.
	Root     string
	TimeZone string
	// GPUHours and ScratchGB are the default monthly GPU hours and scratch
	// GiB of a tenant.
	GPUHours  float64
	ScratchGB float64
	// Tokens are GitHub tokens by account, for private code.
	Tokens map[string]string
	// Poll is how often running jobs are read; Measure how often scratch
	// areas are.
	Poll    time.Duration
	Measure time.Duration
	// URLLife is how long a presigned URL works.
	URLLife time.Duration
	// GitHub is the API base; tests change it.
	GitHub string
	HTTP   *http.Client
	// Reason is set when the configuration is not usable: Probe says it.
	Reason string
}

// job is one create run of a job, under its idempotency key: a later create
// may reuse the reservation (the same name), never the key.
type job struct {
	Key         string `json:"key"`
	Reservation string `json:"reservation"`
	Name        string `json:"name"`
	VMID        string `json:"vmid"`
	Account     string `json:"account"`
	Spec        Spec   `json:"spec"`
	Queue       string `json:"queue,omitempty"`
	Gres        string `json:"gres,omitempty"`
	Dir         string `json:"dir"`
	// Phase: staging, queued (the cluster has it), collecting, done.
	Phase    string    `json:"phase"`
	ID       string    `json:"id,omitempty"`
	State    string    `json:"state,omitempty"`
	Start    string    `json:"start,omitempty"`
	Outcome  string    `json:"outcome,omitempty"`
	GPUHours float64   `json:"gpu_hours,omitempty"`
	Error    string    `json:"error,omitempty"`
	Results  []string  `json:"results,omitempty"`
	Created  time.Time `json:"created"`
	Ended    time.Time `json:"ended,omitzero"`
	// Deleted: the member deleted the job; it is watched only until its
	// usage is final, and its directory goes then.
	Deleted bool `json:"deleted,omitempty"`
	// Submitting: sbatch was called, so the job may exist even when the
	// answer was lost. It is looked for by its tag before anything else.
	Submitting bool `json:"submitting,omitempty"`
	// CancelAsked: a cancel was asked for, and it is sent until it takes.
	CancelAsked bool `json:"cancel_asked,omitempty"`
	// Removed: a deleted job's directory is gone. The record stays a while,
	// so carrel can still read its final usage.
	Removed bool `json:"removed,omitempty"`
}

type scratch struct {
	Key     string  `json:"key"`
	Name    string  `json:"name"`
	VMID    string  `json:"vmid"`
	Account string  `json:"account"`
	GiB     float64 `json:"gib"`
	Known   bool    `json:"known,omitempty"`
	Final   bool    `json:"final,omitempty"`
}

type state struct {
	Runs map[string]*pluginpb.Operation `json:"runs"`
	// RunsAt is when each run started; old ones are dropped.
	RunsAt map[string]time.Time `json:"runs_at"`
	// Bindings: machine VMID to the member's account.
	Bindings map[string]string   `json:"bindings"`
	Jobs     map[string]*job     `json:"jobs"`
	Scratch  map[string]*scratch `json:"scratch"`
}

// Server serves the contract. State is one file in Dir.
type Server struct {
	pluginpb.UnimplementedPluginServer
	Dir string
	Cfg Config

	mu     sync.Mutex
	st     *state
	wake   chan struct{}
	active map[string]bool
	// running counts every goroutine that may still write the state.
	running sync.WaitGroup
}

// NewServer loads the state in dir; Start runs the watchers.
func NewServer(dir string, cfg Config) *Server {
	if cfg.Poll == 0 {
		cfg.Poll = time.Minute
	}
	if cfg.Measure == 0 {
		cfg.Measure = 5 * time.Minute
	}
	if cfg.URLLife == 0 {
		cfg.URLLife = time.Hour
	}
	if cfg.GitHub == "" {
		cfg.GitHub = "https://api.github.com"
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 10 * time.Minute}
	}
	if cfg.Root == "" {
		cfg.Root = "carrel"
	}
	return &Server{Dir: dir, Cfg: cfg, wake: make(chan struct{}, 1), active: map[string]bool{}}
}

const (
	nameSchema = `"name":{"type":"string","pattern":"^[a-z0-9][a-z0-9-]{0,31}$","description":"A name you choose, unique on the machine."}`
	machineArg = `"machine":{"type":"string","description":"One of your machines; HPC tools act for you through it."}`
	gpuArg     = `"gpu":{"type":"object","properties":{"type":{"type":"string","description":"A GPU type hpc_cluster lists, such as h100 or h200."},"count":{"type":"integer","minimum":1,"maximum":64}},"required":["type","count"],"additionalProperties":false}`
	specArgs   = `"command":{"type":"string","maxLength":16384,"description":"Shell commands run in the job's work directory, where inputs and code are."},
"container":{"type":"string","description":"An image to run the command in, where the site supports it."},
` + gpuArg + `,
"max_minutes":{"type":"integer","minimum":1,"maximum":20160,"description":"The job stops then. Until it ends it counts count x max_minutes of GPU time against your monthly quota; then what it used."},
"inputs":{"type":"array","maxItems":50,"items":{"type":"string"},"description":"Files or folders of your scratch area copied into the work directory at the same paths."},
"code":{"type":"object","properties":{"repo":{"type":"string","description":"owner/name on GitHub; a private one needs a token an admin set for you."},"ref":{"type":"string"}},"required":["repo"],"additionalProperties":false},
"outputs":{"type":"array","maxItems":50,"items":{"type":"string"},"description":"Files or folders of the work directory copied to results/<name>/ in your scratch area when the job ends."}`
)

func schema(props string, required ...string) string {
	r, _ := json.Marshal(required)
	return `{"type":"object","properties":{` + props + `},"required":` + string(r) + `,"additionalProperties":false}`
}

func (s *Server) Describe(context.Context, *pluginpb.DescribeRequest) (*pluginpb.DescribeResponse, error) {
	member := func(name, kind, effect, props, description string, required ...string) *pluginpb.OperationType {
		op := &pluginpb.OperationType{Name: name, Member: true, Description: description, ParamsSchema: schema(props, required...),
			ObjectKind: kind, ObjectEffect: effect}
		if kind != "" && effect != "list" {
			op.ObjectParam = "name"
		}
		return op
	}
	nm := machineArg + "," + nameSchema
	ops := []*pluginpb.OperationType{
		{Name: "bind", Description: "Bind a machine to a member's Keycloak account, which names their scratch area. Their HPC tools then take that machine.",
			ParamsSchema: schema(machineArg+`,"account":{"type":"string","pattern":"^[A-Za-z0-9_.-]{1,48}$"}`, "machine", "account"), Idempotent: true},
		{Name: "unbind", Description: "Unbind a machine. Its jobs and scratch area stay.", ParamsSchema: schema(machineArg, "machine"), Idempotent: true},
		member("scratch-create", "scratch", "create", nm, "Make your scratch area: the files your jobs read and the results they write. One per member.", "machine", "name"),
		member("scratch-delete", "scratch", "delete", nm, "Delete every file of your scratch area, and the area.", "machine", "name"),
		member("upload", "", "", machineArg+`,"path":{"type":"string","description":"Where in your scratch area, such as data/train.csv."}`,
			"Get a URL to PUT one file into your scratch area, such as with curl -T. It works for an hour.", "machine", "path"),
		member("files", "", "", machineArg+`,"prefix":{"type":"string","description":"Only paths that start with this, such as results/run1/."}`,
			"List your scratch area's files, each with a URL to download it for an hour.", "machine"),
		member("job-submit", "job", "create", nm+","+specArgs,
			"Run a job on GPUs. It is queued at once; when it ends its outputs are in results/<name>/ and you get a plugin.object.final event with its outcome.",
			"machine", "name", "command", "gpu", "max_minutes"),
		member("job-get", "", "", nm, "Read a job: its state, its outcome once it ended, the GPU hours it used and where its results are.", "machine", "name"),
		member("job-cancel", "job", "use", nm, "Stop a job. Its outputs so far are still copied back, and you get the event.", "machine", "name"),
		member("job-delete", "job", "delete", nm, "Forget a job and remove its work files on the cluster; a running one is stopped first. Its results and GPU hours stay.", "machine", "name"),
		member("job-list", "job", "list", machineArg, "List the machine's jobs under runs: status, queue, GPU hours, results, and for a waiting one when the cluster expects to start it.", "machine"),
		member("cluster", "", "", machineArg+","+gpuArg+`,"max_minutes":{"type":"integer","minimum":1,"maximum":20160}`,
			"Read the cluster now: each GPU type's queue, its limits, GPUs in use and jobs waiting. Give gpu and max_minutes to get when such a job would start if sent now.", "machine"),
	}
	for _, op := range ops {
		switch op.Name {
		case "files", "job-get", "job-list", "cluster":
			op.ReadOnly, op.Idempotent = true, true
			switch op.Name {
			case "files":
				op.OutputList, op.OutputColumns = "files", []string{"path", "bytes"}
			case "job-list":
				op.OutputList, op.OutputColumns = "runs", []string{"name", "status", "outcome", "queue", "gpu_hours", "created"}
			}
		case "upload":
			op.Idempotent = true
		case "scratch-delete", "job-delete":
			op.Destructive = true
		}
	}
	holds := []string{"freeze", "migrate"}
	return &pluginpb.DescribeResponse{Name: "hpc", Version: Version, Contract: Contract,
		Quota: []*pluginpb.QuotaDimension{
			{Name: "hpc_gpu_hours", DefaultLimit: s.Cfg.GPUHours, Unit: "h", Period: "month", PeriodTimeZone: s.Cfg.TimeZone, Title: "GPU hours"},
			{Name: "hpc_scratch_gb", DefaultLimit: s.Cfg.ScratchGB, Unit: "GiB", Title: "Scratch space"},
		},
		Objects: []*pluginpb.ObjectKind{
			{Name: "job", Charges: []*pluginpb.Charge{{Dimension: "hpc_gpu_hours", Amount: 1}}, Holds: holds},
			{Name: "scratch", Charges: []*pluginpb.Charge{{Dimension: "hpc_scratch_gb", Amount: 1}}, Holds: holds},
		},
		Operations: ops}, nil
}

func (s *Server) Probe(context.Context, *pluginpb.ProbeRequest) (*pluginpb.ProbeResponse, error) {
	switch {
	case s.Dir == "":
		return &pluginpb.ProbeResponse{Reason: "STATE_DIRECTORY is not set"}, nil
	case s.Cfg.Reason != "":
		return &pluginpb.ProbeResponse{Reason: s.Cfg.Reason}, nil
	}
	return &pluginpb.ProbeResponse{Supported: true}, nil
}

func (s *Server) path() string { return filepath.Join(s.Dir, "hpc.json") }

// load reads the state once; later calls use the copy in memory.
func (s *Server) load() (*state, error) {
	if s.st != nil {
		return s.st, nil
	}
	st := &state{Runs: map[string]*pluginpb.Operation{}, RunsAt: map[string]time.Time{}, Bindings: map[string]string{}, Jobs: map[string]*job{}, Scratch: map[string]*scratch{}}
	raw, err := os.ReadFile(s.path())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(raw, st); err != nil {
			return nil, err
		}
		if st.RunsAt == nil {
			st.RunsAt = map[string]time.Time{}
		}
	}
	s.st = st
	return st, nil
}

func (s *Server) save() error {
	raw, err := json.Marshal(s.st)
	if err != nil {
		return err
	}
	return durable.Write(s.path(), raw, 0o600)
}

// Start loads the state and runs the watchers until ctx ends. A submit that
// was running when the plugin stopped goes on at the watcher's first pass.
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	_, err := s.load()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.running.Go(func() { s.watch(ctx) })
	return nil
}

type params struct {
	Machine string  `json:"machine"`
	Name    string  `json:"name"`
	Account string  `json:"account"`
	Path    string  `json:"path"`
	Prefix  *string `json:"prefix"`
	Spec
}

func done(op *pluginpb.Operation, result any) *pluginpb.Operation {
	raw, _ := json.Marshal(result)
	op.State, op.Done, op.Progress, op.Result = "succeeded", true, 100, string(raw)
	return op
}

func failed(op *pluginpb.Operation, err error) *pluginpb.Operation {
	op.State, op.Done, op.Error = "failed", true, err.Error()
	var r *refusal
	if errors.As(err, &r) {
		op.ErrorCode = r.code
	}
	return op
}

// madeNothing marks a failed create or delete that changed nothing.
func madeNothing(op *pluginpb.Operation) *pluginpb.Operation {
	op.ErrorDetails = `{"made_nothing":true}`
	return op
}

var objectOps = map[string]bool{"scratch-create": true, "scratch-delete": true, "job-submit": true, "job-cancel": true, "job-delete": true}

func (s *Server) StartOperation(ctx context.Context, r *pluginpb.StartRequest) (*pluginpb.Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Dir == "" {
		return nil, status.Error(codes.Unavailable, "STATE_DIRECTORY is not set")
	}
	st, err := s.load()
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	if op, ok := st.Runs[r.IdempotencyKey]; ok {
		return clone(op), nil
	}
	if s.Cfg.Reason != "" {
		return nil, status.Error(codes.FailedPrecondition, s.Cfg.Reason)
	}
	if objectOps[r.Operation] && r.Reservation == "" {
		return nil, status.Error(codes.InvalidArgument, "an object operation needs a reservation")
	}
	var p params
	if err := json.Unmarshal([]byte(r.Params), &p); err != nil {
		return nil, status.Error(codes.InvalidArgument, "params are not a JSON object")
	}
	op := &pluginpb.Operation{IdempotencyKey: r.IdempotencyKey, State: "running"}
	// Reads and upload URLs are answered once and not kept: a URL is a
	// credential for an hour, and the state file should not collect them.
	keep := !r.DryRun && r.Operation != "files" && r.Operation != "job-get" && r.Operation != "job-list" && r.Operation != "upload" && r.Operation != "cluster"
	out := s.start(ctx, st, r, p, op)
	if out == nil {
		return nil, status.Error(codes.InvalidArgument, fmt.Sprintf("no operation %q", r.Operation))
	}
	if keep {
		st.Runs[r.IdempotencyKey], st.RunsAt[r.IdempotencyKey] = out, time.Now().UTC()
		if err := s.save(); err != nil {
			delete(st.Runs, r.IdempotencyKey)
			return nil, status.Error(codes.Unavailable, err.Error())
		}
	}
	return clone(out), nil
}

// clone copies an operation: the one in the state goes on changing under
// the lock while gRPC sends the answer.
func clone(op *pluginpb.Operation) *pluginpb.Operation {
	return proto.Clone(op).(*pluginpb.Operation)
}

// account is whose scratch area a machine's HPC tools use: the account an
// admin bound the machine to, else the member who called (#1704).
func (st *state) account(vmid, caller string) (string, error) {
	if a := st.Bindings[vmid]; a != "" {
		return a, nil
	}
	if caller != "" {
		return caller, nil
	}
	return "", refuse("conflict", "carrel did not say who called, and this machine is not bound; ask an admin to bind it to your account")
}

func (st *state) jobNamed(vmid, name string) (string, *job) {
	for id, j := range st.Jobs {
		if j.VMID == vmid && j.Name == name && !j.Deleted {
			return id, j
		}
	}
	return "", nil
}

// jobOf is the live job of a reservation: the one not deleted yet.
func (st *state) jobOf(res string) *job {
	for _, j := range st.Jobs {
		if j.Reservation == res && !j.Deleted {
			return j
		}
	}
	return nil
}

func (st *state) scratchOf(account string) (string, *scratch) {
	for res, sc := range st.Scratch {
		if sc.Account == account && !sc.Final {
			return res, sc
		}
	}
	return "", nil
}

// start runs one operation under the lock; a long one finishes in a
// goroutine and returns running. nil: no such operation.
func (s *Server) start(ctx context.Context, st *state, r *pluginpb.StartRequest, p params, op *pluginpb.Operation) *pluginpb.Operation {
	switch r.Operation {
	case "cluster":
		return s.cluster(ctx, p, op)
	case "bind":
		b, err := Bucket(p.Account)
		if err != nil {
			return failed(op, err)
		}
		if r.DryRun {
			return done(op, map[string]any{"machine": p.Machine, "account": p.Account, "scratch": b})
		}
		st.Bindings[p.Machine] = p.Account
		return done(op, map[string]any{"machine": p.Machine, "account": p.Account})
	case "unbind":
		if !r.DryRun {
			delete(st.Bindings, p.Machine)
		}
		return done(op, map[string]any{"machine": p.Machine})
	}
	acct, err := st.account(p.Machine, r.Caller)
	if err != nil {
		if objectOps[r.Operation] {
			madeNothing(op)
		}
		return failed(op, err)
	}
	bucket, err := Bucket(acct)
	if err != nil {
		return failed(op, err)
	}
	switch r.Operation {
	case "scratch-create":
		if _, sc := st.scratchOf(acct); sc != nil {
			return failed(madeNothing(op), refuse("conflict", "you have a scratch area already, %q", sc.Name))
		}
		if r.DryRun {
			return done(op, map[string]any{"name": p.Name})
		}
		st.Scratch[r.Reservation] = &scratch{Key: r.IdempotencyKey, Name: p.Name, VMID: p.Machine, Account: acct}
		s.finish(r.IdempotencyKey, func(ctx context.Context) (any, error) {
			if err := s.Cfg.S3.EnsureBucket(ctx, bucket); err != nil {
				return nil, err
			}
			// Each node's plugin keeps its own state, so the bucket names the
			// area that owns it. A new area takes the bucket over, files and
			// all; the old one, on another node, then stops counting it. A
			// machine that was deleted never locks its member out.
			if err := s.Cfg.S3.Put(ctx, bucket, ownerKey, strings.NewReader(r.Reservation), int64(len(r.Reservation))); err != nil {
				return nil, err
			}
			return map[string]any{"name": p.Name}, nil
		}, func() { delete(st.Scratch, r.Reservation) })
		return op
	case "scratch-delete":
		if r.DryRun {
			return done(op, map[string]any{"name": p.Name})
		}
		s.finish(r.IdempotencyKey, func(ctx context.Context) (any, error) {
			// An area another machine made is not this one's to empty.
			if owner, err := s.owner(ctx, bucket); err != nil {
				return nil, err
			} else if owner != "" && owner != r.Reservation {
				s.mu.Lock()
				if sc := st.Scratch[r.Reservation]; sc != nil {
					sc.GiB, sc.Known, sc.Final = 0, true, true
				}
				s.mu.Unlock()
				return map[string]any{"name": p.Name, "deleted_files": 0}, nil
			}
			objs, _, err := s.Cfg.S3.List(ctx, bucket, "", 0)
			if err != nil && !NotFound(err) {
				return nil, err
			}
			for _, o := range objs {
				if err := s.Cfg.S3.Delete(ctx, bucket, o.Key); err != nil {
					return nil, err
				}
			}
			if err := s.Cfg.S3.DeleteBucket(ctx, bucket); err != nil {
				return nil, err
			}
			s.mu.Lock()
			if sc := st.Scratch[r.Reservation]; sc != nil {
				sc.GiB, sc.Known, sc.Final = 0, true, true
			}
			s.mu.Unlock()
			return map[string]any{"name": p.Name, "deleted_files": len(objs)}, nil
		}, nil)
		return op
	case "upload":
		path, err := CleanPath(p.Path)
		if err != nil {
			return failed(op, err)
		}
		if _, sc := st.scratchOf(acct); sc == nil {
			// The area may have been made from a machine on another node:
			// its bucket says so. Asked with the lock let go.
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			s.mu.Unlock()
			owner, err := s.owner(c, bucket)
			s.mu.Lock()
			cancel()
			if err != nil {
				return failed(op, err)
			}
			if owner == "" {
				return failed(op, refuse("conflict", "make your scratch area first, with scratch-create"))
			}
		}
		return done(op, map[string]any{"path": path, "method": "PUT", "url": s.Cfg.S3.Presign(http.MethodPut, bucket, path, s.Cfg.URLLife),
			"expires_in_seconds": int(s.Cfg.URLLife.Seconds())})
	case "files":
		prefix := ""
		if p.Prefix != nil {
			prefix = *p.Prefix
		}
		// A read answers in its first reply, so it lists now, with the lock
		// let go: a slow S3 must not hold up the other tools and usage.
		lctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		s.mu.Unlock()
		objs, more, err := s.Cfg.S3.List(lctx, bucket, prefix, 200)
		s.mu.Lock()
		cancel()
		if NotFound(err) {
			objs, err = nil, nil
		}
		if err != nil {
			return failed(op, err)
		}
		files := []map[string]any{}
		for _, o := range objs {
			if strings.HasPrefix(o.Key, ".carrel/") {
				continue
			}
			files = append(files, map[string]any{"path": o.Key, "bytes": o.Size, "url": s.Cfg.S3.Presign(http.MethodGet, bucket, o.Key, s.Cfg.URLLife)})
		}
		return done(op, map[string]any{"files": files, "truncated": more})
	case "job-submit":
		spec := p.Spec
		if err := spec.Check(); err != nil {
			return failed(madeNothing(op), err)
		}
		if _, j := st.jobNamed(p.Machine, p.Name); j != nil {
			return failed(madeNothing(op), refuse("conflict", "a job named %q exists on this machine; pick another name or delete it", p.Name))
		}
		// Results go to results/<name>/ of the account's bucket: a name is the
		// account's, on every machine of this node.
		for _, j := range st.Jobs {
			if j.Account == acct && j.Name == p.Name && !j.Deleted {
				return failed(madeNothing(op), refuse("conflict", "you have a job named %q on machine %s; pick another name or delete it", p.Name, j.VMID))
			}
		}
		// A job counts 1 GPU hour at admission and its whole estimate once it is
		// queued: one job of an account is staged at a time, so the next one is
		// admitted against the full estimate. Staging gives up after 90 minutes.
		for _, j := range st.Jobs {
			if j.Account == acct && j.Phase == "staging" && !j.Deleted && time.Since(j.Created) < 2*time.Hour {
				return failed(madeNothing(op), refuse("conflict", "your job %q is still being copied to the cluster; submit again once it is queued", j.Name))
			}
		}
		pl, err := s.Cfg.Backend.Place(spec)
		if err != nil {
			return failed(madeNothing(op), err)
		}
		// Results and logs go to the member's bucket, which collecting makes
		// if it is missing: the area may have been made from a machine on
		// another node, whose plugin keeps its own state.
		view := map[string]any{"name": p.Name, "queue": pl.Queue, "max_gpu_hours": round(spec.GPUHours()), "results": "results/" + p.Name + "/"}
		if r.DryRun {
			return done(op, view)
		}
		id := r.IdempotencyKey
		st.Jobs[id] = &job{Key: id, Reservation: r.Reservation, Name: p.Name, VMID: p.Machine, Account: acct, Spec: spec, Queue: pl.Queue, Gres: pl.Gres,
			Dir: s.Cfg.Root + "/" + safeAccount(acct) + "/" + p.Name + "-" + shortHash(id), Phase: "staging", Created: time.Now().UTC()}
		op.Message = "copying inputs to the cluster"
		s.active[id] = true
		s.running.Go(func() {
			defer s.idle(id)
			s.submit(context.WithoutCancel(ctx), id)
		})
		return op
	case "job-get":
		_, j := st.jobNamed(p.Machine, p.Name)
		if j == nil {
			return failed(op, refuse("not_found", "no job %q on this machine", p.Name))
		}
		return done(op, jobView(j))
	case "job-list":
		jobs := []map[string]any{}
		for _, j := range st.Jobs {
			if j.VMID == p.Machine && !j.Deleted {
				jobs = append(jobs, jobView(j))
			}
		}
		sort.Slice(jobs, func(a, b int) bool { return jobs[a]["created"].(string) < jobs[b]["created"].(string) })
		s.addStarts(ctx, st, p.Machine, jobs)
		// "jobs" is carrel's key for a job listing: it puts its own records
		// there, so the plugin's view goes under "runs".
		return done(op, map[string]any{"runs": jobs})
	case "job-cancel", "job-delete":
		j := st.jobOf(r.Reservation)
		if j == nil {
			if r.Operation == "job-delete" {
				return done(op, map[string]any{"name": p.Name})
			}
			return failed(op, refuse("not_found", "no job %q on this machine", p.Name))
		}
		if r.DryRun {
			return done(op, jobView(j))
		}
		if j.Phase != "done" {
			j.CancelAsked = true
		}
		if r.Operation == "job-delete" {
			j.Deleted = true
		}
		s.poke()
		return done(op, jobView(j))
	}
	return nil
}

func round(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }

// jobFields are what carrel shows of a job beside its usage (contract
// ObjectUsage.fields): text only, no URL, as carrel keeps them.
func jobFields(j *job) map[string]string {
	f := map[string]string{"status": j.Phase, "queue": j.Queue, "results": "results/" + j.Name + "/"}
	if j.State != "" {
		f["cluster_state"] = j.State
	}
	if j.State == "PENDING" && j.Start != "" {
		f["estimated_start"] = j.Start
	}
	if j.Error != "" {
		e := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, j.Error)
		if len(e) > 200 {
			e = strings.ToValidUTF8(e[:197], "") + "..."
		}
		f["error"] = e
	}
	return f
}

func jobView(j *job) map[string]any {
	v := map[string]any{"name": j.Name, "status": j.Phase, "created": j.Created.Format(time.RFC3339), "max_gpu_hours": round(j.Spec.GPUHours()),
		"results": "results/" + j.Name + "/", "queue": j.Queue}
	if j.State != "" {
		v["cluster_state"] = j.State
	}
	if j.Outcome != "" {
		v["outcome"], v["gpu_hours"] = j.Outcome, round(j.GPUHours)
	}
	if j.Error != "" {
		v["error"] = j.Error
	}
	if !j.Ended.IsZero() {
		v["ended"] = j.Ended.Format(time.RFC3339)
	}
	if len(j.Results) > 0 {
		v["files"] = j.Results
	}
	return v
}

// The cluster reads below answer in a read's first reply, so they run with
// the lock let go and a short limit: a slow cluster must not hold up the
// other tools and usage. The caller holds s.mu.

// clusterReader is a backend that can say how busy it is.
type clusterReader interface {
	Cluster(context.Context) ([]QueueLoad, error)
	Estimate(context.Context, Spec) (string, string, error)
	Starts(context.Context, []string) (map[string]string, error)
}

func (s *Server) cluster(ctx context.Context, p params, op *pluginpb.Operation) *pluginpb.Operation {
	b, ok := s.Cfg.Backend.(clusterReader)
	if !ok {
		return failed(op, refuse("unsupported", "this cluster does not report its load"))
	}
	c, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	s.mu.Unlock()
	defer s.mu.Lock()
	queues, err := b.Cluster(c)
	if err != nil {
		return failed(op, err)
	}
	out := map[string]any{"queues": queues, "time_zone": "the cluster's local time (Asia/Taipei for NYCU)"}
	if p.GPU.Type != "" {
		spec := Spec{GPU: p.GPU, MaxMinutes: p.MaxMinutes}
		if spec.MaxMinutes == 0 {
			spec.MaxMinutes = 60
		}
		queue, at, err := b.Estimate(c, spec)
		var rf *refusal
		switch {
		case errors.As(err, &rf):
			return failed(op, err)
		case err != nil:
			out["estimate"] = map[string]any{"queue": queue, "error": err.Error()}
		default:
			out["estimate"] = map[string]any{"queue": queue, "gpus": spec.GPU.Count, "max_minutes": spec.MaxMinutes, "starts_at": at}
		}
	}
	return done(op, out)
}

// addStarts adds the cluster's expected start to each waiting job of a
// listing. A cluster that cannot say leaves the listing as it is.
func (s *Server) addStarts(ctx context.Context, st *state, vmid string, jobs []map[string]any) {
	b, ok := s.Cfg.Backend.(clusterReader)
	if !ok {
		return
	}
	byName := map[string]string{}
	ids := []string{}
	for _, j := range st.Jobs {
		if j.VMID == vmid && !j.Deleted && j.Phase == "queued" && j.ID != "" && (j.State == "" || j.State == "PENDING") {
			byName[j.Name] = j.ID
			ids = append(ids, j.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	s.mu.Unlock()
	starts, err := b.Starts(c, ids)
	s.mu.Lock()
	if err != nil {
		return
	}
	for _, v := range jobs {
		if at := starts[byName[v["name"].(string)]]; at != "" {
			v["estimated_start"] = at
		}
	}
}

func safeAccount(a string) string {
	b, _ := Bucket(a)
	return strings.TrimPrefix(b, "carrel-")
}

// ownerKey is where a bucket names the scratch area that owns it.
const ownerKey = ".carrel/owner"

// owner is the reservation of the scratch area that owns a bucket: "" when
// the bucket or its marker is missing.
func (s *Server) owner(ctx context.Context, bucket string) (string, error) {
	r, _, err := s.Cfg.S3.Get(ctx, bucket, ownerKey)
	if NotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, 512))
	return string(b), err
}

// shortHash names a create run in a directory: 12 hex digits of its key.
func shortHash(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:6])
}

func (s *Server) idle(id string) {
	s.mu.Lock()
	delete(s.active, id)
	s.mu.Unlock()
}

func (s *Server) token(account string) string { return s.Cfg.Tokens[TokenKey(account)] }

// finish runs work in the background and ends the operation key with its
// result; undo runs, under the lock, when work fails.
func (s *Server) finish(key string, work func(context.Context) (any, error), undo func()) {
	s.running.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		res, err := work(ctx)
		s.mu.Lock()
		defer s.mu.Unlock()
		op := s.st.Runs[key]
		if op == nil {
			return
		}
		if err != nil {
			if undo != nil {
				undo()
				madeNothing(op)
			}
			failed(op, err)
		} else {
			done(op, res)
		}
		_ = s.save()
	})
}

func (s *Server) GetOperation(_ context.Context, r *pluginpb.GetRequest) (*pluginpb.Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	op, ok := st.Runs[r.IdempotencyKey]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "no operation %q", r.IdempotencyKey)
	}
	return clone(op), nil
}

// Cancel returns the operation as it is: a submit stops at a safe point on
// its own, and a job is stopped with job-cancel.
func (s *Server) Cancel(ctx context.Context, r *pluginpb.CancelRequest) (*pluginpb.Operation, error) {
	return s.GetOperation(ctx, &pluginpb.GetRequest{IdempotencyKey: r.IdempotencyKey})
}

// ReportUsage: a job counts the most it can use until it ends, then what
// it used, final, with its outcome; a scratch area what it holds now.
func (s *Server) ReportUsage(_ context.Context, r *pluginpb.UsageRequest) (*pluginpb.UsageResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	out := &pluginpb.UsageResponse{}
	for _, q := range r.Objects {
		u := &pluginpb.ObjectUsage{Reservation: q.Reservation, IdempotencyKey: q.IdempotencyKey}
		if j := st.Jobs[q.IdempotencyKey]; j != nil && j.Reservation == q.Reservation {
			switch j.Phase {
			case "staging":
				continue
			case "done":
				u.Amount, u.Final, u.Outcome = map[string]float64{"hpc_gpu_hours": round(j.GPUHours)}, true, j.Outcome
			default:
				u.Amount = map[string]float64{"hpc_gpu_hours": round(j.Spec.GPUHours())}
			}
			u.Fields = jobFields(j)
			out.Objects = append(out.Objects, u)
			continue
		}
		if sc := st.Scratch[q.Reservation]; sc != nil && sc.Key == q.IdempotencyKey && sc.Known {
			u.Amount, u.Final = map[string]float64{"hpc_scratch_gb": round(sc.GiB)}, sc.Final
			out.Objects = append(out.Objects, u)
		}
	}
	return out, nil
}

func (s *Server) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// update runs f on job res under the lock and saves; false when the job is
// gone.
func (s *Server) update(res string, f func(j *job)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.st.Jobs[res]
	if j == nil {
		return false
	}
	f(j)
	_ = s.save()
	return true
}

func (s *Server) snapshot(res string) (job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.st.Jobs[res]
	if j == nil {
		return job{}, false
	}
	return *j, true
}

// submit stages a job's code and inputs and queues it. It ends the submit
// operation: succeeded once queued; failed, having made nothing that costs,
// only when the job is proved not queued. When that cannot be told, as when
// the connection drops after sbatch, the job stays and the watcher asks
// again.
func (s *Server) submit(ctx context.Context, id string) {
	j, ok := s.snapshot(id)
	if !ok || j.Phase != "staging" {
		return
	}
	tag := "carrel:" + id
	ctx, cancel := context.WithTimeout(ctx, 90*time.Minute)
	defer cancel()
	fail := func(err error) {
		_ = s.Cfg.Backend.Remove(ctx, j.Dir)
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.st.Jobs, id)
		if op := s.st.Runs[j.Key]; op != nil {
			failed(madeNothing(op), err)
		}
		_ = s.save()
	}
	// settle decides a run that may have reached sbatch: adopt the job if
	// the cluster has it, fail it if the cluster says it has none, and
	// otherwise leave it for the next pass.
	settle := func(cause error) {
		found, err := s.find(ctx, tag)
		switch {
		case err != nil:
			s.update(id, func(x *job) { x.Error = "queueing, not yet known if queued: " + err.Error() })
		case found != "":
			s.queued(id, found)
		case cause != nil:
			fail(fmt.Errorf("queueing: %w", cause))
		default:
			fail(errors.New("the plugin stopped before queueing; submit again"))
		}
	}
	if j.Submitting {
		settle(nil)
		return
	}
	pr, pw := io.Pipe()
	staged := make(chan error, 1)
	go func() {
		err := s.stage(ctx, j, pw)
		pw.CloseWithError(err)
		staged <- err
	}()
	err := s.Cfg.Backend.Prepare(ctx, j.Dir, pr)
	pr.CloseWithError(errors.New("the cluster stopped reading"))
	// The stage's own error says more than tar's about a cut stream.
	if serr := <-staged; serr != nil {
		fail(serr)
		return
	}
	if err != nil {
		fail(fmt.Errorf("copying inputs: %w", err))
		return
	}
	if cur, ok := s.snapshot(id); !ok || cur.CancelAsked {
		fail(refuse("conflict", "cancelled before it was queued"))
		return
	}
	if !s.update(id, func(x *job) { x.Submitting = true }) {
		return
	}
	jobID, err := s.Cfg.Backend.Submit(ctx, Submission{Dir: j.Dir, Name: "carrel-" + j.Name, Command: j.Spec.Command, GPUs: j.Spec.GPU.Count,
		Minutes: j.Spec.MaxMinutes, Queue: j.Queue, Gres: j.Gres, Tag: tag})
	if err != nil {
		settle(err)
		return
	}
	s.queued(id, jobID)
}

// queued records the cluster's id of a job and ends its submit.
func (s *Server) queued(id, jobID string) {
	s.mu.Lock()
	if x := s.st.Jobs[id]; x != nil {
		x.ID, x.Phase, x.Submitting, x.Error = jobID, "queued", false, ""
		if op := s.st.Runs[x.Key]; op != nil {
			done(op, jobView(x))
		}
	}
	_ = s.save()
	s.mu.Unlock()
	s.poke()
}

// find looks for a job the plugin may have queued before it stopped.
func (s *Server) find(ctx context.Context, tag string) (string, error) {
	f, ok := s.Cfg.Backend.(interface {
		Find(context.Context, string) (string, error)
	})
	if !ok {
		return "", nil
	}
	return f.Find(ctx, tag)
}

// stage writes one tar stream: the code first, then each input.
func (s *Server) stage(ctx context.Context, j job, w io.Writer) error {
	tw := tar.NewWriter(w)
	if j.Spec.Code != nil {
		if err := s.code(ctx, j, tw); err != nil {
			return err
		}
	}
	bucket, _ := Bucket(j.Account)
	for _, in := range j.Spec.Inputs {
		objs, _, err := s.Cfg.S3.List(ctx, bucket, in, 0)
		if err != nil {
			return err
		}
		n := 0
		for _, o := range objs {
			// in names a file, or a folder: the key itself or under in/.
			if o.Key != in && !strings.HasPrefix(o.Key, strings.TrimSuffix(in, "/")+"/") {
				continue
			}
			body, size, err := s.Cfg.S3.Get(ctx, bucket, o.Key)
			if err != nil {
				return err
			}
			err = tw.WriteHeader(&tar.Header{Name: o.Key, Mode: 0o644, Size: size, Typeflag: tar.TypeReg, ModTime: time.Now()})
			if err == nil {
				_, err = io.Copy(tw, body)
			}
			body.Close()
			if err != nil {
				return err
			}
			n++
		}
		if n == 0 {
			return refuse("not_found", "input %q is not in your scratch area", in)
		}
	}
	return tw.Close()
}

// code copies a GitHub repository's tarball into tw without its top folder.
func (s *Server) code(ctx context.Context, j job, tw *tar.Writer) error {
	ref := j.Spec.Code.Ref
	u := s.Cfg.GitHub + "/repos/" + j.Spec.Code.Repo + "/tarball"
	if ref != "" {
		u += "/" + ref
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if t := s.token(j.Account); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := s.Cfg.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return refuse("not_found", "GitHub has no %s at %q that your token can read", j.Spec.Code.Repo, or(ref, "the default branch"))
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub answered %s", resp.Status)
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		_, rest, ok := strings.Cut(h.Name, "/")
		if !ok || rest == "" || h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeSymlink {
			continue
		}
		h.Name = rest
		h.Uname, h.Gname, h.Uid, h.Gid = "", "", 0, 0
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := io.Copy(tw, tr); err != nil {
			return err
		}
	}
}

func or(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// watch reads queued jobs every Poll, and scratch areas every Measure.
func (s *Server) watch(ctx context.Context) {
	tick := time.NewTicker(s.Cfg.Poll)
	defer tick.Stop()
	measured := time.Time{}
	for {
		s.pass(ctx)
		if time.Since(measured) >= s.Cfg.Measure {
			s.measure(ctx)
			measured = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.wake:
		}
	}
}

// pass moves each queued job one step: cancel when asked, read it, and
// once it ended collect its outputs.
func (s *Server) pass(ctx context.Context) {
	s.mu.Lock()
	res := []string{}
	for r, j := range s.st.Jobs {
		if (j.Phase == "staging" || j.Phase == "queued" || j.Phase == "collecting" || (j.Phase == "done" && j.Deleted && !j.Removed)) && !s.active[r] {
			res = append(res, r)
			s.active[r] = true
		}
	}
	s.mu.Unlock()
	for _, r := range res {
		s.running.Go(func() {
			defer s.idle(r)
			c, cancel := context.WithTimeout(ctx, 2*time.Hour)
			defer cancel()
			if j, ok := s.snapshot(r); ok && j.Phase == "staging" {
				s.submit(c, r)
				return
			}
			s.step(c, r)
		})
	}
}

func (s *Server) step(ctx context.Context, res string) {
	j, ok := s.snapshot(res)
	if !ok {
		return
	}
	if j.Phase == "done" {
		// A deleted job that ended: its usage is final, its files go. The
		// record goes after recordLife.
		if err := s.Cfg.Backend.Remove(ctx, j.Dir); err == nil {
			s.update(res, func(x *job) { x.Removed = true })
		}
		return
	}
	if j.Phase == "queued" {
		if j.CancelAsked {
			_ = s.Cfg.Backend.Cancel(ctx, j.ID)
		}
		st, err := s.Cfg.Backend.Status(ctx, j.ID)
		if err != nil {
			return
		}
		if !st.Done {
			s.update(res, func(x *job) { x.State, x.Start = st.State, st.Start })
			return
		}
		s.update(res, func(x *job) {
			x.State, x.Outcome, x.GPUHours, x.Phase, x.Ended = st.State, st.Outcome, st.GPUHours, "collecting", time.Now().UTC()
		})
		j, _ = s.snapshot(res)
	}
	files, err := s.collect(ctx, j)
	if err != nil {
		s.update(res, func(x *job) { x.Error = "copying results: " + err.Error() })
		return
	}
	s.update(res, func(x *job) { x.Phase, x.Results, x.Error = "done", files, "" })
	if j.Deleted {
		s.poke()
	}
}

// collect copies a job's outputs and logs into results/<name>/ of its
// scratch area and returns their paths.
func (s *Server) collect(ctx context.Context, j job) ([]string, error) {
	bucket, _ := Bucket(j.Account)
	// The member may have deleted the area while the job ran: its results
	// still need a place, or the job would never end.
	if err := s.Cfg.S3.EnsureBucket(ctx, bucket); err != nil {
		return nil, err
	}
	prefix := "results/" + j.Name + "/"
	pr, pw := io.Pipe()
	errc := make(chan error, 1)
	go func() {
		err := s.Cfg.Backend.Collect(ctx, j.Dir, j.Spec.Outputs, pw)
		pw.CloseWithError(err)
		errc <- err
	}()
	files := []string{}
	tr := tar.NewReader(pr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			pr.CloseWithError(err)
			<-errc
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		name := h.Name
		switch {
		case strings.HasPrefix(name, "work/"):
			name = strings.TrimPrefix(name, "work/")
		case strings.HasPrefix(name, ".carrel/"):
			name = "logs/" + strings.TrimPrefix(name, ".carrel/")
		default:
			continue
		}
		if _, err := CleanPath(name); err != nil {
			continue
		}
		if err := s.Cfg.S3.Put(ctx, bucket, prefix+name, tr, h.Size); err != nil {
			pr.CloseWithError(err)
			<-errc
			return nil, err
		}
		files = append(files, prefix+name)
	}
	// tar pads its stream past the end marker: read the rest, or the
	// writer blocks.
	_, _ = io.Copy(io.Discard, pr)
	if err := <-errc; err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// recordLife is how long a deleted job's record outlives its end: past any
// usage pass carrel could still make.
const recordLife = 40 * 24 * time.Hour

// measure reads how much each scratch area holds, and drops old records.
func (s *Server) measure(ctx context.Context) {
	s.mu.Lock()
	for res, j := range s.st.Jobs {
		if j.Removed && time.Since(j.Ended) > recordLife {
			delete(s.st.Jobs, res)
		}
	}
	for key, at := range s.st.RunsAt {
		if op := s.st.Runs[key]; op != nil && op.Done && time.Since(at) > recordLife {
			delete(s.st.Runs, key)
			delete(s.st.RunsAt, key)
		}
	}
	areas := map[string]string{}
	for res, sc := range s.st.Scratch {
		if !sc.Final {
			areas[res] = sc.Account
		}
	}
	s.mu.Unlock()
	for res, acct := range areas {
		bucket, err := Bucket(acct)
		if err != nil {
			continue
		}
		c, cancel := context.WithTimeout(ctx, 5*time.Minute)
		owner, oerr := s.owner(c, bucket)
		if oerr == nil && owner != "" && owner != res {
			cancel()
			// Another area took the bucket over: this one holds nothing now.
			s.mu.Lock()
			if sc := s.st.Scratch[res]; sc != nil && !sc.Final {
				sc.GiB, sc.Known, sc.Final = 0, true, true
				_ = s.save()
			}
			s.mu.Unlock()
			continue
		}
		n, err := s.Cfg.S3.Size(c, bucket)
		cancel()
		if err != nil {
			continue
		}
		s.mu.Lock()
		if sc := s.st.Scratch[res]; sc != nil && !sc.Final {
			sc.GiB, sc.Known = float64(n)/(1<<30), true
			_ = s.save()
		}
		s.mu.Unlock()
	}
}

// TokensFromEnv reads GITHUB_TOKEN_<ACCOUNT> variables: the account in
// upper case with every other character as _.
func TokensFromEnv(environ []string) map[string]string {
	out := map[string]string{}
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.HasPrefix(k, "GITHUB_TOKEN_") && v != "" {
			out[strings.TrimPrefix(k, "GITHUB_TOKEN_")] = v
		}
	}
	return out
}

// TokenKey is the variable suffix of an account's token: the account in
// upper case with - as _, and for any other account (another character, or
// upper case) a hash of it after, so two accounts never share a token.
func TokenKey(account string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(account) {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if !plainAccount(account) {
		b.WriteString("_" + strings.ToUpper(shortHash(strings.ToLower(account))[:8]))
	}
	return b.String()
}
