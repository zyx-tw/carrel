package hpc

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

// Spec is a job as a member describes it, the same for every backend
// (#1701): what to run, on how many of which GPU, for how long, and which
// files go in and come back.
type Spec struct {
	Command    string   `json:"command,omitempty"`
	Container  string   `json:"container,omitempty"`
	GPU        GPU      `json:"gpu"`
	MaxMinutes int      `json:"max_minutes"`
	Inputs     []string `json:"inputs,omitempty"`
	Code       *Code    `json:"code,omitempty"`
	Outputs    []string `json:"outputs,omitempty"`
}

type GPU struct {
	Type  string `json:"type"`
	Count int    `json:"count"`
}

// Code is a GitHub repository unpacked into the work directory first.
type Code struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref,omitempty"`
}

var (
	safeWord = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,31}$`)
	safePath = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_./-]{0,255}$`)
	repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)
	refName  = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,200}$`)
)

const (
	maxPaths   = 50
	maxCommand = 16 << 10
)

// refusal is a member's mistake or a thing this site cannot do: code is a
// carrel error code.
type refusal struct {
	code string
	msg  string
}

func (r *refusal) Error() string { return r.msg }

func refuse(code, format string, a ...any) error {
	return &refusal{code, fmt.Sprintf(format, a...)}
}

// CleanPath checks a path relative to a scratch area or a work directory.
func CleanPath(p string) (string, error) {
	p = strings.TrimPrefix(p, "./")
	if !safePath.MatchString(p) || strings.HasSuffix(p, "/") && len(p) == 1 {
		return "", refuse("invalid", "path %q: use letters, digits, _ . - and /", p)
	}
	for _, seg := range strings.Split(strings.TrimSuffix(p, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", refuse("invalid", "path %q: no empty, . or .. parts", p)
		}
	}
	return p, nil
}

// Check cleans s in place or says what is wrong with it.
func (s *Spec) Check() error {
	if s.Container != "" {
		return refuse("unsupported", "this site runs commands only, not containers")
	}
	s.Command = strings.TrimSpace(s.Command)
	if s.Command == "" || len(s.Command) > maxCommand {
		return refuse("invalid", "command is required, up to %d bytes", maxCommand)
	}
	if !safeWord.MatchString(s.GPU.Type) || s.GPU.Count < 1 {
		return refuse("invalid", "gpu needs a type and a count of 1 or more")
	}
	if s.MaxMinutes < 1 {
		return refuse("invalid", "max_minutes must be 1 or more")
	}
	if len(s.Inputs) > maxPaths || len(s.Outputs) > maxPaths {
		return refuse("invalid", "at most %d inputs and %d outputs", maxPaths, maxPaths)
	}
	for _, list := range [][]string{s.Inputs, s.Outputs} {
		for i, p := range list {
			c, err := CleanPath(p)
			if err != nil {
				return err
			}
			list[i] = c
		}
	}
	if s.Code != nil {
		if !repoName.MatchString(s.Code.Repo) || (s.Code.Ref != "" && (!refName.MatchString(s.Code.Ref) || strings.Contains(s.Code.Ref, ".."))) {
			return refuse("invalid", "code.repo is owner/name on GitHub, code.ref a branch, tag or commit")
		}
	}
	return nil
}

// GPUHours is the most a spec can use: what a job counts until it ends.
func (s Spec) GPUHours() float64 {
	return float64(s.GPU.Count) * float64(s.MaxMinutes) / 60
}

// plainAccount: the account, in lower case as Keycloak keeps it, is
// letters, digits and -, so it maps to a bucket, a token and a directory as
// it is.
func plainAccount(account string) bool {
	for _, r := range strings.ToLower(account) {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// Bucket is the scratch bucket of a Keycloak account: carrel-<account>,
// lowercase, with _ and other characters as -. Any other account than a
// plain one gets a hash of its lower case after, so two accounts never share a bucket.
func Bucket(account string) (string, error) {
	var b strings.Builder
	for _, r := range strings.ToLower(account) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	name := "carrel-" + strings.Trim(b.String(), "-")
	if len(name) > len("carrel-") && !plainAccount(account) {
		h := sha256.Sum256([]byte(strings.ToLower(account)))
		name += "-" + hex.EncodeToString(h[:4])
	}
	if len(name) <= len("carrel-") || len(name) > 63 {
		return "", refuse("invalid", "account %q does not make a bucket name", account)
	}
	return name, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
