package hpc

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// TestSSHLive reaches the real login node when HPC_SSH_LIVE=1, through the
// jump host when HPC_JUMP is set. It changes nothing on the cluster: it
// reads the account, finds Slurm and asks about a job id that does not
// exist. Then it checks the jump host forwards nothing else.
func TestSSHLive(t *testing.T) {
	if os.Getenv("HPC_SSH_LIVE") != "1" {
		t.Skip("HPC_SSH_LIVE is not 1")
	}
	key, _ := base64.StdEncoding.DecodeString(os.Getenv("HPC_JUMP_KEY"))
	cfg := SSHConfig{Addr: os.Getenv("HPC_ADDR"), User: os.Getenv("HPC_USER"), Password: os.Getenv("HPC_PASSWORD"), HostKey: os.Getenv("HPC_HOST_KEY"),
		Jump: os.Getenv("HPC_JUMP"), JumpKey: key, JumpHostKey: os.Getenv("HPC_JUMP_HOST_KEY")}
	h, err := NewSSH(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := context.Background()
	var out bytes.Buffer
	b := &Slurm{Host: h, Prelude: "source /etc/profile.d/modules.sh 2>/dev/null || true\nmodule load slurm 2>/dev/null || true"}
	if err := h.Run(ctx, b.script("id -un\ncommand -v sbatch squeue sacct scancel\nread -r line; echo got:$line\n"), strings.NewReader("from-stdin\n"), &out); err != nil {
		t.Fatal(err)
	}
	t.Logf("login node: %q", out.String())
	if !strings.HasPrefix(out.String(), cfg.User+"\n") || !strings.Contains(out.String(), "got:from-stdin") || strings.Count(out.String(), "/") < 4 {
		t.Fatalf("unexpected: %q", out.String())
	}
	st, err := b.Status(ctx, "999999999")
	t.Logf("status of a missing job: %+v %v", st, err)
	if err != nil || st.Done {
		t.Fatal("a missing job read as done")
	}
	id, err := b.Find(ctx, "carrel:no-such-tag")
	if err != nil || id != "" {
		t.Fatalf("find: %q %v", id, err)
	}
	if cfg.Jump == "" {
		return
	}
	// The jump key opens no shell and reaches no other port.
	user, addr, _ := strings.Cut(cfg.Jump, "@")
	signer, _ := ssh.ParsePrivateKey(key)
	hk, algos, _ := fixedKey(cfg.JumpHostKey)
	jc, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: hk, HostKeyAlgorithms: algos})
	if err != nil {
		t.Fatal(err)
	}
	defer jc.Close()
	if c, err := jc.Dial("tcp", "140.113.9.253:443"); err == nil {
		c.Close()
		t.Fatal("the jump host forwarded to port 443")
	}
	if c, err := jc.Dial("tcp", "1.1.1.1:443"); err == nil {
		c.Close()
		t.Fatal("the jump host forwarded to 1.1.1.1")
	}
	if s, err := jc.NewSession(); err == nil {
		if out, err := s.CombinedOutput("id"); err == nil {
			t.Fatalf("the jump host ran a command: %q", out)
		}
	}
}
