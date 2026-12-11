package hpc

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Host runs a bash script on the HPC's login node, as the plugin's HPC
// account, with stdin and stdout streamed. The script's stderr comes back
// in the error when it fails.
type Host interface {
	Run(ctx context.Context, script string, stdin io.Reader, stdout io.Writer) error
	Close() error
}

// ExitError is a script that ran and exited non-zero.
type ExitError struct {
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("exit %d: %s", e.Code, strings.TrimSpace(e.Stderr))
}

// SSHConfig reaches the login node, through a jump host when Jump is set
// (#1701): a site whose egress the HPC does not allow goes through one that
// it does. The jump host's key should be limited to forwarding the login
// node's port (permitopen, no-pty, no shell).
type SSHConfig struct {
	Addr     string // host:port of the login node
	User     string
	Password string
	HostKey  string // the login node's key, authorized_keys form

	Jump        string // user@host:port, or empty
	JumpKey     []byte // PEM private key for the jump host
	JumpHostKey string // the jump host's key, authorized_keys form
}

// SSH is a Host over one shared SSH connection, redialled when it drops.
type SSH struct {
	cfg  SSHConfig
	mu   sync.Mutex
	conn *ssh.Client
	jump *ssh.Client
}

// NewSSH checks cfg and returns a Host that dials on first use.
func NewSSH(cfg SSHConfig) (*SSH, error) {
	if cfg.Addr == "" || cfg.User == "" || cfg.Password == "" || cfg.HostKey == "" {
		return nil, errors.New("the HPC address, user, password and host key are all required")
	}
	if cfg.Jump != "" && (len(cfg.JumpKey) == 0 || cfg.JumpHostKey == "") {
		return nil, errors.New("a jump host needs its key and its host key")
	}
	return &SSH{cfg: cfg}, nil
}

// fixedKey accepts exactly the key in line, and asks the server for its
// type of key, so a server with several keys offers that one.
func fixedKey(line string) (ssh.HostKeyCallback, []string, error) {
	k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return nil, nil, fmt.Errorf("host key: %w", err)
	}
	algos := []string{k.Type()}
	if k.Type() == ssh.KeyAlgoRSA {
		algos = []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	return ssh.FixedHostKey(k), algos, nil
}

func (s *SSH) dial() (*ssh.Client, error) {
	hk, algos, err := fixedKey(s.cfg.HostKey)
	if err != nil {
		return nil, err
	}
	conf := &ssh.ClientConfig{User: s.cfg.User, Auth: []ssh.AuthMethod{ssh.Password(s.cfg.Password),
		ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
			out := make([]string, len(qs))
			for i := range qs {
				out[i] = s.cfg.Password
			}
			return out, nil
		})}, HostKeyCallback: hk, HostKeyAlgorithms: algos, Timeout: 15 * time.Second}
	if s.cfg.Jump == "" {
		return ssh.Dial("tcp", s.cfg.Addr, conf)
	}
	user, addr, ok := strings.Cut(s.cfg.Jump, "@")
	if !ok {
		return nil, errors.New("the jump host is user@host:port")
	}
	signer, err := ssh.ParsePrivateKey(s.cfg.JumpKey)
	if err != nil {
		return nil, fmt.Errorf("jump key: %w", err)
	}
	jhk, jalgos, err := fixedKey(s.cfg.JumpHostKey)
	if err != nil {
		return nil, err
	}
	jump, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: jhk,
		HostKeyAlgorithms: jalgos, Timeout: 15 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("jump host: %w", err)
	}
	nc, err := jump.Dial("tcp", s.cfg.Addr)
	if err != nil {
		jump.Close()
		return nil, fmt.Errorf("through the jump host: %w", err)
	}
	c, chans, reqs, err := ssh.NewClientConn(nc, s.cfg.Addr, conf)
	if err != nil {
		jump.Close()
		return nil, err
	}
	s.jump = jump
	return ssh.NewClient(c, chans, reqs), nil
}

func (s *SSH) client() (*ssh.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil {
		if _, _, err := s.conn.SendRequest("keepalive@openssh.com", true, nil); err == nil {
			return s.conn, nil
		}
		s.closeLocked()
	}
	c, err := s.dial()
	if err != nil {
		return nil, err
	}
	s.conn = c
	return c, nil
}

func (s *SSH) closeLocked() {
	if s.conn != nil {
		s.conn.Close()
		s.conn = nil
	}
	if s.jump != nil {
		s.jump.Close()
		s.jump = nil
	}
}

// Close drops the connection.
func (s *SSH) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeLocked()
	return nil
}

// Run sends the script as the first part of stdin: bash reads it whole,
// then the script reads the rest of stdin itself. The script never appears
// on a command line, so no other user of the login node sees it in ps.
func (s *SSH) Run(ctx context.Context, script string, stdin io.Reader, stdout io.Writer) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	sess, err := c.NewSession()
	if err != nil {
		s.mu.Lock()
		s.closeLocked()
		s.mu.Unlock()
		return err
	}
	defer sess.Close()
	return runScript(ctx, script, stdin, stdout, func(cmd string, in io.Reader, out, errw io.Writer) (func() error, func()) {
		sess.Stdin, sess.Stdout, sess.Stderr = in, out, errw
		return func() error {
				err := sess.Run(cmd)
				var ee *ssh.ExitError
				if errors.As(err, &ee) {
					return &ExitError{Code: ee.ExitStatus()}
				}
				return err
			}, func() {
				_ = sess.Signal(ssh.SIGKILL)
				sess.Close()
			}
	})
}

// runScript wraps a script so that it arrives base64 encoded on the command
// line's first stdin line, then runs it with the rest of stdin.
func runScript(ctx context.Context, script string, stdin io.Reader, stdout io.Writer,
	start func(cmd string, in io.Reader, out, errw io.Writer) (func() error, func())) error {
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	if stdout == nil {
		stdout = io.Discard
	}
	var stderr bytes.Buffer
	head := base64.StdEncoding.EncodeToString([]byte(script)) + "\n"
	// read -r takes the first line; the script then reads the rest of fd 0.
	// eval keeps the script off every command line, where ps would show it.
	cmd := `IFS= read -r s && eval "$(printf %s "$s" | base64 -d)"`
	run, kill := start(cmd, io.MultiReader(strings.NewReader(head), stdin), stdout, &limited{w: &stderr, n: 16 << 10})
	done := make(chan error, 1)
	go func() { done <- run() }()
	select {
	case err := <-done:
		var ee *ExitError
		if errors.As(err, &ee) {
			ee.Stderr = stderr.String()
		}
		return err
	case <-ctx.Done():
		kill()
		<-done
		return ctx.Err()
	}
}

type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}

// Local is a Host that runs scripts with the local bash, as a stand-in HPC
// for tests and for a test site (HPC_FAKE): its home is Dir, and fake
// sbatch, squeue, scancel and sacct come first on PATH.
type Local struct {
	Dir string
}

// NewLocal makes dir a fake login node: a home and a bin of fake Slurm.
func NewLocal(dir string) (*Local, error) {
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		return nil, err
	}
	for name, body := range fakeSlurm {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o700); err != nil {
			return nil, err
		}
	}
	return &Local{Dir: dir}, nil
}

func (l *Local) Close() error { return nil }

// shims call the fake Slurm through bash: a plugin's state directory may
// not allow running files from it.
func (l *Local) shims() string {
	var b strings.Builder
	for name := range fakeSlurm {
		fmt.Fprintf(&b, "%s() { bash %q \"$@\"; }\n", name, filepath.Join(l.Dir, "bin", name))
	}
	return b.String()
}

func (l *Local) Run(ctx context.Context, script string, stdin io.Reader, stdout io.Writer) error {
	return runScript(ctx, l.shims()+script, stdin, stdout, func(cmd string, in io.Reader, out, errw io.Writer) (func() error, func()) {
		c := exec.Command("bash", "-c", cmd)
		c.Dir = l.Dir
		c.Env = []string{"HOME=" + l.Dir, "PATH=" + filepath.Join(l.Dir, "bin") + ":/usr/local/bin:/usr/bin:/bin", "FAKE_SLURM=" + filepath.Join(l.Dir, ".slurm")}
		c.Stdin, c.Stdout, c.Stderr = in, out, errw
		// Started here, so kill reads a process that exists.
		started := c.Start()
		return func() error {
				if started != nil {
					return started
				}
				err := c.Wait()
				var ee *exec.ExitError
				if errors.As(err, &ee) {
					return &ExitError{Code: ee.ExitCode()}
				}
				return err
			}, func() {
				if started == nil {
					_ = c.Process.Kill()
				}
			}
	})
}

// fakeSlurm runs a job at once in the background and keeps its state in
// $FAKE_SLURM/<id>: enough of sbatch, squeue, scancel and sacct for the
// plugin's calls. A job's GPU count comes from --gres=gpu:...:N.
var fakeSlurm = map[string]string{
	// scontrol show partition P -o, and scontrol show hostnames n[1-2].
	"scontrol": `#!/bin/bash
case "$1 $2" in
"show partition") echo "PartitionName=$3 Nodes=n[1-2]";;
"show hostnames") echo n1; echo n2;;
esac
`,
	// The cluster's status service.
	"curl": `#!/bin/bash
for a in "$@"; do case "$a" in
*/queue) echo '{"pending_by_partition":{"trialq":3},"running_by_partition":{"trialq":1}}';;
*/nodes) echo '[{"name":"n1","gpu_total":8,"gpu_used":8},{"name":"n2","gpu_total":8,"gpu_used":2},{"name":"x9","gpu_total":8,"gpu_used":0}]';;
esac; done
`,
	"sbatch": `#!/bin/bash
set -eu
mkdir -p "$FAKE_SLURM"
for a in "$@"; do [ "$a" = --test-only ] && { echo "sbatch: Job 99 to start at 2030-01-02T03:04:05 using 8 processors on nodes n1 in partition p" >&2; exit 0; }; done
id=$(( $(cat "$FAKE_SLURM/next" 2>/dev/null || echo 1000) + 1 )); echo $id > "$FAKE_SLURM/next"
dir=. out=/dev/null err=/dev/null gpus=0 comment=
while [ $# -gt 1 ]; do case "$1" in
  -D) dir=$2; shift 2;; -o) out=$2; shift 2;; -e) err=$2; shift 2;;
  --gres=*) gpus=${1##*:}; shift;; --comment=*) comment=${1#--comment=}; shift;;
  -c) cpus=$2; shift 2;; --mem=*) mem=${1#--mem=}; shift;;
  --parsable) shift;; *) shift;; esac; done
script=$(realpath "$1"); dir=$(realpath "$dir")
j="$FAKE_SLURM/$id"; mkdir -p "$j"; echo "$gpus" > "$j/gpus"; echo "$comment" > "$j/comment"; echo "${cpus:-} ${mem:-}" > "$j/size"; date +%s > "$j/start"; echo RUNNING > "$j/state"
( cd "$dir" && bash "$script" >"$out" 2>"$err"; rc=$?; date +%s > "$j/end"
  if [ "$(cat "$j/state")" = RUNNING ]; then if [ $rc = 0 ]; then echo COMPLETED > "$j/state"; else echo FAILED > "$j/state"; fi; fi ) </dev/null >/dev/null 2>&1 &
echo $! > "$j/pid"
echo $id
`,
	"squeue": `#!/bin/bash
# squeue -h -j <id> -o '%T|%S', or squeue -h -u <user> -o '%i|%k'
id=; start=; while [ $# -gt 0 ]; do case "$1" in -j) id=$2; shift 2;; --start) start=1; shift;; *) shift;; esac; done
# squeue --start -t PD -j a,b -o '%i|%S': a job marked PENDING starts in 2030.
if [ -n "$start" ]; then for i in ${id//,/ }; do [ "$(cat "$FAKE_SLURM/$i/state" 2>/dev/null)" = PENDING ] && echo "$i|2030-01-02T03:04:05"; done; exit 0; fi
if [ -z "$id" ]; then for j in "$FAKE_SLURM"/[0-9]*; do [ -d "$j" ] && [ "$(cat "$j/state")" = RUNNING ] && echo "${j##*/}|$(cat "$j/comment")"; done; exit 0; fi
s=$(cat "$FAKE_SLURM/$id/state" 2>/dev/null) || exit 0
case "$s" in RUNNING) echo "RUNNING|2020-01-02T03:04:05";; PENDING) echo "PENDING|2030-01-02T03:04:05";; esac
exit 0
`,
	"scancel": `#!/bin/bash
id=${@: -1}; j="$FAKE_SLURM/$id"; [ -d "$j" ] || exit 1
echo CANCELLED > "$j/state"; kill -- -"$(cat "$j/pid")" 2>/dev/null; kill "$(cat "$j/pid")" 2>/dev/null; date +%s > "$j/end"; exit 0
`,
	"sacct": `#!/bin/bash
# sacct -X -n -P -j <id> -o State,ElapsedRaw,AllocTRES, or -S ... -o JobID,Comment
id=; while [ $# -gt 0 ]; do case "$1" in -j) id=$2; shift 2;; *) shift;; esac; done
if [ -z "$id" ]; then for j in "$FAKE_SLURM"/[0-9]*; do [ -d "$j" ] && echo "${j##*/}|$(cat "$j/comment")"; done; exit 0; fi
j="$FAKE_SLURM/$id"; [ -d "$j" ] || exit 0
end=$(cat "$j/end" 2>/dev/null || date +%s); el=$(( end - $(cat "$j/start") ))
el=$(( el * ${FAKE_SLURM_SCALE:-1} ))
echo "$(cat "$j/state")|$el|billing=1,cpu=1,gres/gpu=$(cat "$j/gpus"),node=1"
`,
}
