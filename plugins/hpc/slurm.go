package hpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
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
	// Start is when a waiting job is expected to start, or when a running
	// one started, in the cluster's local time; empty when unknown.
	Start string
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
	// CPUsPerGPU and MemGBPerGPU size a job of this queue; 0 takes the
	// backend's.
	CPUsPerGPU, MemGBPerGPU int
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
		if len(f) < 4 || len(f) > 7 {
			return nil, fmt.Errorf("queue %q is not type:partition:max_minutes:max_gpus[:gres[:cpus_per_gpu:mem_gb_per_gpu]]", part)
		}
		gres := ""
		size := [2]int{}
		if len(f) == 7 {
			for i, v := range f[5:] {
				n, err := strconv.Atoi(v)
				if err != nil || n < 1 {
					return nil, fmt.Errorf("queue %q: cpus_per_gpu and mem_gb_per_gpu are whole numbers", part)
				}
				size[i] = n
			}
		} else if len(f) == 6 {
			return nil, fmt.Errorf("queue %q: give both cpus_per_gpu and mem_gb_per_gpu", part)
		}
		if len(f) >= 5 && f[4] != "" {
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
		out = append(out, Queue{GPU: f[0], Partition: f[1], MaxMinutes: mins, MaxGPUs: gpus, Gres: gres, CPUsPerGPU: size[0], MemGBPerGPU: size[1]})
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
	// StatusURL is the cluster's status service, read with curl from the
	// login node: GET /queue and /nodes (NYCU's). Empty: hpc_cluster shows
	// the queues' limits only.
	StatusURL string
	// CPUsPerGPU and MemGBPerGPU size a job by its GPUs; 0 means 8 and 64.
	// Without them Slurm may ask for a whole node's memory, which a
	// queue's limit then never lets run.
	CPUsPerGPU  int
	MemGBPerGPU int
}

func (b *Slurm) perGPU(partition string) (int, int) {
	c, m := b.CPUsPerGPU, b.MemGBPerGPU
	for _, q := range b.Queues {
		if q.Partition == partition && q.CPUsPerGPU > 0 {
			c, m = q.CPUsPerGPU, q.MemGBPerGPU
		}
	}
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
	var out bytes.Buffer
	err := b.Host.Run(ctx, b.script(fmt.Sprintf(`cat > %[1]s/.carrel/job.sh
sbatch --parsable -J %[2]s %[4]s --comment=%[3]s -D %[1]s/work -o "$HOME"/%[1]s/.carrel/stdout.log -e "$HOME"/%[1]s/.carrel/stderr.log %[1]s/.carrel/job.sh
`, q(j.Dir), q(j.Name), q(j.Tag), b.size(j.Queue, j.Gres, j.GPUs, j.Minutes))), strings.NewReader(job), &out)
	if err != nil {
		return "", err
	}
	id, _, _ := strings.Cut(strings.TrimSpace(out.String()), ";")
	if _, err := strconv.Atoi(id); err != nil {
		return "", fmt.Errorf("sbatch answered %q", strings.TrimSpace(out.String()))
	}
	return id, nil
}

// size is what a job asks of the cluster: queue, GPUs, CPUs, memory, time.
func (b *Slurm) size(partition, gres string, gpus, minutes int) string {
	cpus, mem := b.perGPU(partition)
	return fmt.Sprintf("-p %s --gres=gpu:%s%d -c %d --mem=%dG -t %d", q(partition), gresPrefix(gres), gpus, cpus*gpus, mem*gpus, minutes)
}

// startAt reads sbatch --test-only's answer: "... to start at <time> using ...".
var startAt = regexp.MustCompile(`to start at (\S+)`)

// clockTime is a time as Slurm prints one, 2030-01-02T03:04:05.
var clockTime = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d$`)

// Estimate asks the cluster when a job of this size would start now,
// without queueing it (sbatch --test-only). The time is the cluster's local
// time, as Slurm prints it.
func (b *Slurm) Estimate(ctx context.Context, s Spec) (string, string, error) {
	pl, err := b.Place(s)
	if err != nil {
		return "", "", err
	}
	var out bytes.Buffer
	err = b.Host.Run(ctx, b.script(fmt.Sprintf("sbatch --test-only -J carrel-estimate %s --wrap true 2>&1 || true\n", b.size(pl.Queue, pl.Gres, s.GPU.Count, s.MaxMinutes))), nil, &out)
	if err != nil {
		return pl.Queue, "", err
	}
	m := startAt.FindStringSubmatch(out.String())
	if m == nil {
		return pl.Queue, "", fmt.Errorf("the cluster did not estimate: %s", strings.TrimSpace(lastLine(out.String())))
	}
	return pl.Queue, m[1], nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// Starts are the cluster's estimated start times of pending jobs, by id;
// a job it has no estimate for is left out.
func (b *Slurm) Starts(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	list := []string{}
	for _, id := range ids {
		if _, err := strconv.Atoi(id); err == nil {
			list = append(list, id)
		}
	}
	var buf bytes.Buffer
	err := b.Host.Run(ctx, b.script(fmt.Sprintf("squeue -h --start -t PD -j %s -o '%%i|%%S' 2>/dev/null || true\n", strings.Join(list, ","))), nil, &buf)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(buf.String(), "\n") {
		id, at, ok := strings.Cut(strings.TrimSpace(line), "|")
		if ok && at != "" && at != "N/A" {
			out[id] = at
		}
	}
	return out, nil
}

// QueueLoad is one queue now: its limits, its GPUs and its jobs.
type QueueLoad struct {
	GPU        string `json:"gpu"`
	Queue      string `json:"queue"`
	MaxMinutes int    `json:"max_minutes"`
	MaxGPUs    int    `json:"max_gpus_per_job"`
	GPUsTotal  int    `json:"gpus_total"`
	GPUsUsed   int    `json:"gpus_in_use"`
	Pending    int    `json:"jobs_pending"`
	Running    int    `json:"jobs_running"`
}

// Cluster reads every queue's load. GPUs and job counts come from the
// cluster's status service (StatusURL), read from the login node, since
// Slurm hides other members' jobs and nodes; without it they are -1.
func (b *Slurm) Cluster(ctx context.Context) ([]QueueLoad, error) {
	out := []QueueLoad{}
	for _, qu := range b.Queues {
		out = append(out, QueueLoad{GPU: qu.GPU, Queue: qu.Partition, MaxMinutes: qu.MaxMinutes, MaxGPUs: qu.MaxGPUs, GPUsTotal: -1, GPUsUsed: -1, Pending: -1, Running: -1})
	}
	if b.StatusURL == "" {
		return out, nil
	}
	var s strings.Builder
	parts := []string{}
	for _, qu := range b.Queues {
		if !contains(parts, qu.Partition) {
			parts = append(parts, qu.Partition)
		}
	}
	for _, p := range parts {
		fmt.Fprintf(&s, "echo \"P %s $(scontrol show hostnames \"$(scontrol show partition %s -o 2>/dev/null | grep -o 'Nodes=[^ ]*' | cut -d= -f2)\" 2>/dev/null | tr '\\n' ' ')\"\n", p, q(p))
	}
	fmt.Fprintf(&s, "echo ---\ncurl -s --max-time 10 %s/queue; echo\necho ---\ncurl -s --max-time 10 %s/nodes; echo\n", q(b.StatusURL), q(b.StatusURL))
	var buf bytes.Buffer
	if err := b.Host.Run(ctx, b.script(s.String()), nil, &buf); err != nil {
		return nil, err
	}
	sec := strings.SplitN(buf.String(), "---", 3)
	if len(sec) != 3 {
		return nil, errors.New("the cluster's status was cut short")
	}
	nodesOf := map[string][]string{}
	for _, line := range strings.Split(sec[0], "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "P" {
			nodesOf[f[1]] = f[2:]
		}
	}
	var qs struct {
		Pending map[string]int `json:"pending_by_partition"`
		Running map[string]int `json:"running_by_partition"`
	}
	var nodes []struct {
		Name  string `json:"name"`
		Total int    `json:"gpu_total"`
		Used  int    `json:"gpu_used"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(sec[1])), &qs); err != nil {
		return nil, fmt.Errorf("reading the queue status: %w", err)
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(sec[2])), &nodes); err != nil {
		return nil, fmt.Errorf("reading the node status: %w", err)
	}
	for i := range out {
		out[i].Pending, out[i].Running = qs.Pending[out[i].Queue], qs.Running[out[i].Queue]
		out[i].GPUsTotal, out[i].GPUsUsed = 0, 0
		for _, n := range nodes {
			if contains(nodesOf[out[i].Queue], n.Name) {
				out[i].GPUsTotal += n.Total
				out[i].GPUsUsed += n.Used
			}
		}
	}
	return out, nil
}

func (b *Slurm) Status(ctx context.Context, id string) (Status, error) {
	var out bytes.Buffer
	err := b.Host.Run(ctx, b.script(fmt.Sprintf("squeue -h -j %s -o '%%T|%%S' 2>/dev/null || true\necho ---\nsacct -X -n -P -j %s -o State,ElapsedRaw,AllocTRES\n", q(id), q(id))), nil, &out)
	if err != nil {
		return Status{}, err
	}
	queue, acct, _ := strings.Cut(out.String(), "---")
	if s := strings.TrimSpace(queue); s != "" {
		state, start, _ := strings.Cut(strings.Fields(s)[0], "|")
		if !clockTime.MatchString(start) {
			start = "" // N/A, Unknown
		}
		return Status{State: state, Start: start}, nil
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
