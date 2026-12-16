//go:build linux

package svc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckToken(t *testing.T) {
	good := TokenPrefix + strings.Repeat("a", 64)
	if err := CheckToken(good); err != nil {
		t.Fatal(err)
	}
	for token, want := range map[string]string{
		"":                       "empty",
		strings.Repeat("a", 64):  "does not start with cfh_",
		good[:40] + " " + "tail": "white space",
	} {
		err := CheckToken(token)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%d characters: got %v, want %q", len(token), err, want)
		}
		if err != nil && len(token) > 9 && strings.Contains(err.Error(), token) {
			t.Error("the error repeats the token")
		}
	}
}

// fakeHost is a directory with every program, and the files of cfg.
func fakeHost(t *testing.T) (string, Config, string) {
	t.Helper()
	dir := t.TempDir()
	put := func(name, text string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, p := range programs {
		put(p.name, "#!/bin/sh\nexit 0\n", 0o755)
	}
	cfg := Config{Firecracker: put("firecracker", "", 0o755), Jailer: put("jailer", "", 0o755), Kernel: put("vmlinux", "", 0o644)}
	t.Setenv("PATH", dir)
	return dir, cfg, put("init", "", 0o755)
}

// problems is Preflight's error without the one about /dev/kvm, which a test
// machine may lack.
func problems(cfg Config, initPath string) string {
	err := Preflight(cfg, initPath)
	if err == nil {
		return ""
	}
	var lines []string
	for _, line := range strings.Split(err.Error(), "\n") {
		if !strings.Contains(line, "/dev/kvm") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func TestPreflightAcceptsACompleteHost(t *testing.T) {
	_, cfg, initPath := fakeHost(t)
	if got := problems(cfg, initPath); got != "" {
		t.Fatal(got)
	}
}

func TestPreflightNamesEverythingThatIsMissing(t *testing.T) {
	dir, cfg, initPath := fakeHost(t)
	for _, name := range []string{"nft", "conntrack", "vmlinux"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(cfg.Jailer, 0o644); err != nil {
		t.Fatal(err)
	}
	got := problems(cfg, initPath)
	for _, want := range []string{"nft is not installed (Debian package nftables)", "conntrack is not installed", "the guest kernel is missing", "the jailer at"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
}

// Debian 13's mkfs.ext4 without libarchive fails only when it reads a tar
// stream (#1795).
func TestPreflightFindsMkfsWithoutLibarchive(t *testing.T) {
	dir, cfg, initPath := fakeHost(t)
	script := "#!/bin/sh\necho 'you need libarchive to be able to process tarballs' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "mkfs.ext4"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	got := problems(cfg, initPath)
	if !strings.Contains(got, "libarchive13t64") || !strings.Contains(got, "process tarballs") {
		t.Fatal(got)
	}
}
