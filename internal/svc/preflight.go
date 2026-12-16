//go:build linux

package svc

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// TokenPrefix starts every service host token. The control plane refuses a
// token without it before it looks for the host.
const TokenPrefix = "cfh_"

// programs are what the router and the builds run, with the Debian package
// that holds each.
var programs = []struct{ name, pkg string }{
	{"nft", "nftables"},
	{"conntrack", "conntrack"},
	{"ip", "iproute2"},
	{"tc", "iproute2"},
	{"sysctl", "procps"},
	{"mount", "mount"},
	{"mkfs.ext4", "e2fsprogs"},
}

// CheckToken says what is wrong with the host's token, or nil. It never
// repeats the token.
func CheckToken(token string) error {
	switch {
	case token == "":
		return errors.New("is empty")
	case !strings.HasPrefix(token, TokenPrefix):
		return fmt.Errorf("does not start with %s: the control plane refuses such a token", TokenPrefix)
	case strings.ContainsAny(token, " \t\r\n"):
		return errors.New("has white space in it")
	}
	return nil
}

// Preflight says everything this host lacks to run and build services, in one
// error: without it each gap shows only later, as a failed wake or build.
func Preflight(cfg Config, initPath string) error {
	var missing []error
	for _, p := range programs {
		if _, err := exec.LookPath(p.name); err != nil {
			missing = append(missing, fmt.Errorf("%s is not installed (Debian package %s)", p.name, p.pkg))
		} else if p.name == "mkfs.ext4" {
			missing = append(missing, checkTarSupport())
		}
	}
	for _, f := range []struct {
		what, path string
		run        bool
	}{
		{"firecracker", cfg.Firecracker, true},
		{"the jailer", cfg.Jailer, true},
		{"the guest kernel", cfg.Kernel, false},
		{"carrel-svc-init", initPath, true},
	} {
		info, err := os.Stat(f.path)
		switch {
		case err != nil:
			missing = append(missing, fmt.Errorf("%s is missing: %w", f.what, err))
		case !info.Mode().IsRegular() || f.run && info.Mode()&0o111 == 0:
			missing = append(missing, fmt.Errorf("%s at %s is not an executable file", f.what, f.path))
		}
	}
	if _, err := os.Stat("/dev/kvm"); err != nil {
		missing = append(missing, errors.New("/dev/kvm is missing: this machine needs nested virtualization"))
	}
	return errors.Join(missing...)
}

// checkTarSupport makes a small file system from a tar stream, as every build
// does. mkfs.ext4 loads libarchive only then, so nothing else shows that it
// is missing.
func checkTarSupport() error {
	dir, err := os.MkdirTemp("", "carrel-svcd-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	var stream bytes.Buffer
	w := tar.NewWriter(&stream)
	if err := errors.Join(w.WriteHeader(&tar.Header{Name: "probe", Mode: 0o644, Typeflag: tar.TypeReg}), w.Close()); err != nil {
		return err
	}
	source, target := filepath.Join(dir, "probe.tar"), filepath.Join(dir, "probe.ext4")
	if err := errors.Join(os.WriteFile(source, stream.Bytes(), 0o600), os.WriteFile(target, nil, 0o600), os.Truncate(target, 4<<20)); err != nil {
		return err
	}
	if out, err := exec.Command("mkfs.ext4", "-q", "-F", "-d", source, target).CombinedOutput(); err != nil {
		return fmt.Errorf("mkfs.ext4 cannot read a tar stream, so every build would fail (Debian package libarchive13t64): %s", bytes.TrimSpace(out))
	}
	return nil
}
