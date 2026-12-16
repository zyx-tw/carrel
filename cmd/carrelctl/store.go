package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// site is one signed-in site, kept in a file of its own that only its owner
// may read.
type site struct {
	Origin   string    `json:"origin"`
	ClientID string    `json:"client_id"`
	Access   string    `json:"access_token"`
	Refresh  string    `json:"refresh_token,omitempty"`
	Expires  time.Time `json:"expires"`
}

// configDir is where the sites are kept; CARRELCTL_HOME moves it.
func configDir() (string, error) {
	if dir := os.Getenv("CARRELCTL_HOME"); dir != "" {
		return dir, nil
	}
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "carrelctl"), err
}

// siteOrigin reads a site's address as people type it: with or without the
// scheme and a path such as /mcp. Only a loopback address may be plain HTTP.
func siteOrigin(s string) (string, error) {
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil {
		return "", usagef("%q is not a site's address, such as https://carrel.example.org", s)
	}
	if host := u.Hostname(); u.Scheme != "https" && (u.Scheme != "http" || host != "127.0.0.1" && host != "localhost") {
		return "", usagef("the site's address starts with https://")
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

func siteFile(origin, suffix string) (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	_, host, _ := strings.Cut(origin, "://")
	return filepath.Join(dir, strings.ReplaceAll(host, ":", "_")+suffix), nil
}

// writePrivate replaces a file in one step, readable by its owner only.
func writePrivate(path string, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*") // 0600
	if err != nil {
		return err
	}
	_, err = f.Write(body)
	err = errors.Join(err, f.Close())
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

func readJSON(path string, v any) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}

func (s *site) save() error {
	path, err := siteFile(s.Origin, ".site.json")
	if err != nil {
		return err
	}
	return writePrivate(path, s)
}

func loadSite(origin string) (*site, error) {
	path, err := siteFile(origin, ".site.json")
	if err != nil {
		return nil, err
	}
	s := &site{}
	if err := readJSON(path, s); errors.Is(err, fs.ErrNotExist) {
		return nil, usagef("you are not signed in to %s. Run: carrelctl login %s", origin, origin)
	} else if err != nil {
		return nil, usagef("cannot read %s: %v", path, err)
	}
	return s, nil
}

func savedSites() ([]string, error) {
	dir, err := configDir()
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.site.json"))
	if err != nil {
		return nil, err
	}
	all := []string{}
	for _, f := range files {
		s := site{}
		if readJSON(f, &s) == nil && s.Origin != "" {
			all = append(all, s.Origin)
		}
	}
	sort.Strings(all)
	return all, nil
}

func chosenFile() (string, error) {
	dir, err := configDir()
	return filepath.Join(dir, "current.json"), err
}

func chooseSite(origin string) error {
	path, err := chosenFile()
	if err != nil {
		return err
	}
	return writePrivate(path, map[string]string{"site": origin})
}

// chosenSite is the default site, or "".
func chosenSite() string {
	path, err := chosenFile()
	if err != nil {
		return ""
	}
	var v struct {
		Site string `json:"site"`
	}
	_ = readJSON(path, &v)
	return v.Site
}

func currentSite() (*site, error) {
	if s := os.Getenv("CARREL_SITE"); s != "" {
		origin, err := siteOrigin(s)
		if err != nil {
			return nil, err
		}
		return loadSite(origin)
	}
	origin := chosenSite()
	if origin == "" {
		return nil, usagef("no site is chosen. Run: carrelctl login <https://your-site>")
	}
	return loadSite(origin)
}

// lockSite makes one carrelctl at a time renew a site's token: the site gives
// a new refresh token with each renewal. A lock left by a killed process
// counts for 30 seconds.
func lockSite(origin string) (func(), error) {
	path, err := siteFile(origin, ".lock")
	if err != nil {
		return nil, err
	}
	for start := time.Now(); ; time.Sleep(50 * time.Millisecond) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) > 30*time.Second {
			_ = os.Remove(path)
		}
		if time.Since(start) > 45*time.Second {
			return nil, usagef("another carrelctl holds %s", path)
		}
	}
}
