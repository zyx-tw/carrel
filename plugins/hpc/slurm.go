package hpc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Backend runs jobs on one kind of cluster. The plugin speaks only this, so
// another cluster is another Backend; the first is Slurm (#1701).
type Backend interface {
	// Place picks where a spec runs, or says why it cannot.
	Place(s Spec) (Placement, error)
	// Prepare makes the job's directory and unpacks the tar stream in into
	// its work directory. A second call adds to it.
	Prepare(ctx context.Context, dir string, in io.Reader) error
	// Submit queues the job and returns its id.
	Submit(ctx context.Context, j Submission) (string, error)
	// Status reads a job: done once it will not run any more.
	Status(ctx context.Context, id string) (Status, error)
	Cancel(ctx context.Context, id string) error
	// Collect writes a tar stream of the paths under the work directory
	// that exist, and of the job's logs under ".carrel/".
	Collect(ctx context.Context, dir string, paths []string, out io.Writer) error
	// Remove deletes the job's directory.
	Remove(ctx context.Context, dir string) error
}

// Placement is where a spec runs: the backend's queue and its limits.
type Placement struct {
	Queue string `json:"queue"`
	Gres  string `json:"gres,omitempty"`
}

// Submission is a placed job ready to queue.
type Submission struct {
	Dir     string
	Name    string
	Command string
	GPUs    int
	Minutes int
	Queue   string
	Gres    string
	// Tag marks the job on the cluster, so the plugin can find it again.
	Tag string
}

// Status is what the cluster says of a job.
type Status struct {
	Done bool
	// State is the cluster's word, such as PENDING, RUNNING, COMPLETED.
	State string
	// Outcome, once done: succeeded, failed or cancelled.
	Outcome string
	// GPUHours is what the job used, once done.
	GPUHours float64
}

// Queue is one Slurm partition the plugin may use for a GPU type, up to
// its limits.
type Queue struct {
	GPU        string
	Partition  string
	MaxMinutes int
	MaxGPUs    int
	// Gres is the cluster's name of the GPU in --gres=gpu:<gres>:N; empty
	// asks for --gres=gpu:N.
	Gres string
}

// ParseQueues reads "type:partition:max_minutes:max_gpus[:gres],..." in
// order of preference.
func ParseQueues(s string) ([]Queue, error) {
	out := []Queue{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		f := strings.Split(part, ":")
		if len(f) != 4 && len(f) != 5 {
			return nil, fmt.Errorf("queue %q is not type:partition:max_minutes:max_gpus[:gres]", part)
		}
		gres := ""
		if len(f) == 5 {
			if !safeWord.MatchString(f[4]) {
				return nil, fmt.Errorf("queue %q: gres %q", part, f[4])
			}
			gres = f[4]
		}
		mins, err1 := strconv.Atoi(f[2])
		gpus, err2 := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil || mins < 1 || gpus < 1 || !safeWord.MatchString(f[0]) || !safeWord.MatchString(f[1]) {
			return nil, fmt.Errorf("queue %q is not type:partition:max_minutes:max_gpus", part)
		}
		out = append(out, Queue{GPU: f[0], Partition: f[1], MaxMinutes: mins, MaxGPUs: gpus, Gres: gres})
	}
	if len(out) == 0 {
		return nil, errors.New("no queues")
	}
	return out, nil
}

// Slurm is the Backend of a Slurm cluster reached through a Host. Every
// path it writes is under Root, relative to the account's home.
type Slurm struct {
	Host   Host
	Queues []Queue
	// Prelude runs first in every script, such as "module load slurm".
	Prelude string
	// CPUsPerGPU and MemGBPerGPU size a job by its GPUs; 0 means 8 and 64.
	// Without them Slurm may ask for a whole node's memory, which a
	// queue's limit then never lets run.
	CPUsPerGPU  int
	MemGBPerGPU int
}

func (b *Slurm) perGPU() (int, int) {
	c, m := b.CPUsPerGPU, b.MemGBPerGPU
	if c <= 0 {
		c = 8
	}
	if m <= 0 {
		m = 64
	}
	return c, m
}

func (b *Slurm) Place(s Spec) (Placement, error) {
	known := false
	for _, q := range b.Queues {
		if q.GPU != s.GPU.Type {
			continue
		}
		known = true
		if s.GPU.Count <= q.MaxGPUs && s.MaxMinutes <= q.MaxMinutes {
			return Placement{Queue: q.Partition, Gres: q.Gres}, nil
		}
	}
	if !known {
		types := []string{}
		for _, q := range b.Queues {
			if !contains(types, q.GPU) {
				types = append(types, q.GPU)
			}
		}
		return Placement{}, &refusal{"unsupported", fmt.Sprintf("no GPU type %q here; there are %s", s.GPU.Type, strings.Join(types, ", "))}
	}
	return Placement{}, &refusal{"invalid", fmt.Sprintf("%d %s GPUs for %d minutes is more than this site allows one job", s.GPU.Count, s.GPU.Type, s.MaxMinutes)}
}

func (b *Slurm) script(body string) string {
	// The prelude runs before set -u: module scripts read unset variables.
	return b.Prelude + "\nset -euo pipefail\ncd \"$HOME\"\n" + body
}

func (b *Slurm) Prepare(ctx context.Context, dir string, in io.Reader) error {
	return b.Host.Run(ctx, b.script(fmt.Sprintf("mkdir -p %s/work %s/.carrel\ntar -x -f - -C %s/work --no-same-owner --no-same-permissions\n", q(dir), q(dir), q(dir))), in, nil)
}

func (b *Slurm) Submit(ctx context.Context, j Submission) (string, error) {
	job := "#!/bin/bash\n" + j.Command + "\n"
	cpus, mem := b.perGPU()
	var out bytes.Buffer
	err := b.Host.Run(ctx, b.script(fmt.Sprintf(`cat > %[1]s/.carrel/job.sh
sbatch --parsable -J %[2]s -p %[3]s --gres=gpu:%[7]s%[4]d -c %[8]d --mem=%[9]dG -t %[5]d --comment=%[6]s -D %[1]s/work -o "$HOME"/%[1]s/.carrel/stdout.log -e "$HOME"/%[1]s/.carrel/stderr.log %[1]s/.carrel/job.sh
`, q(j.Dir), q(j.Name), q(j.Queue), j.GPUs, j.Minutes, q(j.Tag), gresPrefix(j.Gres), cpus*j.GPUs, mem*j.GPUs)), strings.NewReader(job), &out)
	if err != nil {
		return "", err
	}
	id, _, _ := strings.Cut(strings.TrimSpace(out.String()), ";")
	if _, err := strconv.Atoi(id); err != nil {
		return "", fmt.Errorf("sbatch answered %q", strings.TrimSpace(out.String()))
	}
	return id, nil
}

func (b *Slurm) Status(ctx context.Context, id string) (Status, error) {
	var out bytes.Buffer
	err := b.Host.Run(ctx, b.script(fmt.Sprintf("squeue -h -j %s -o %%T 2>/dev/null || true\necho ---\nsacct -X -n -P -j %s -o State,ElapsedRaw,AllocTRES\n", q(id), q(id))), nil, &out)
	if err != nil {
		return Status{}, err
	}
	queue, acct, _ := strings.Cut(out.String(), "---")
	if s := strings.TrimSpace(queue); s != "" {
		return Status{State: strings.Fields(s)[0]}, nil
	}
	line := strings.TrimSpace(acct)
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	f := strings.Split(line, "|")
	if len(f) < 3 {
		// Not in the queue and not yet in accounting: ask again later.
		return Status{State: "UNKNOWN"}, nil
	}
	state := strings.Fields(f[0])
	st := Status{State: "UNKNOWN"}
	if len(state) > 0 {
		st.State = state[0]
	}
	switch st.State {
	case "PENDING", "RUNNING", "CONFIGURING", "COMPLETING", "SUSPENDED", "REQUEUED", "RESIZING", "UNKNOWN":
		return st, nil
	case "COMPLETED":
		st.Outcome = "succeeded"
	case "CANCELLED":
		st.Outcome = "cancelled"
	default:
		st.Outcome = "failed"
	}
	st.Done = true
	secs, _ := strconv.ParseFloat(f[1], 64)
	st.GPUHours = float64(gresGPUs(f[2])) * secs / 3600
	return st, nil
}

func gresPrefix(g string) string {
	if g == "" {
		return ""
	}
	return g + ":"
}

// gresGPUs reads gres/gpu=N from an AllocTRES list.
func gresGPUs(tres string) int {
	for _, kv := range strings.Split(tres, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "gres/gpu" {
			n, _ := strconv.Atoi(v)
			return n
		}
	}
	return 0
}

// Find returns the id of the job tagged tag, from the queue or the last
// 2 days of accounting, or "".
func (b *Slurm) Find(ctx context.Context, tag string) (string, error) {
	var out bytes.Buffer
	err := b.Host.Run(ctx, b.script(`squeue -h -u "$(id -un)" -o '%i|%k' 2>/dev/null || true
sacct -X -n -P -S now-2days -o JobID,Comment 2>/dev/null || true
`), nil, &out)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if id, c, ok := strings.Cut(strings.TrimSpace(line), "|"); ok && c == tag {
			return id, nil
		}
	}
	return "", nil
}

func (b *Slurm) Cancel(ctx context.Context, id string) error {
	return b.Host.Run(ctx, b.script(fmt.Sprintf("scancel %s\n", q(id))), nil, nil)
}

func (b *Slurm) Collect(ctx context.Context, d string, paths []string, out io.Writer) error {
	args := []string{}
	for _, p := range paths {
		args = append(args, q(p))
	}
	return b.Host.Run(ctx, b.script(fmt.Sprintf(`cd %s
set --
for p in %s; do [ -e "work/$p" ] && set -- "$@" "work/$p"; done
for p in .carrel/stdout.log .carrel/stderr.log; do [ -e "$p" ] && set -- "$@" "$p"; done
tar -c -f - --no-recursion --files-from <(for p; do find "$p" \( -type f -o -type d \); done)
`, q(d), strings.Join(args, " "))), nil, out)
}

func (b *Slurm) Remove(ctx context.Context, d string) error {
	return b.Host.Run(ctx, b.script(fmt.Sprintf("rm -rf -- %s\n", q(d))), nil, nil)
}

// q quotes s for bash.
func q(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
