package conf

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestParseDialTarget(t *testing.T) {
	for raw, want := range map[string]struct {
		host string
		port int
		err  bool
	}{
		"":              {err: true},
		"[201::1]:7001": {host: "201::1", port: 7001},
		"[201::1]:x":    {err: true},
		"[201::1]":      {host: "201::1", port: 7777},
		"10.0.0.1:7001": {host: "10.0.0.1", port: 7001},
		"10.0.0.1:x":    {err: true},
		"host:":         {host: "host", port: 0, err: true},
		"201::1":        {host: "201::1", port: 7777},
		"bob":           {host: "bob", port: 7777},
		"a b:1":         {host: "a b:1", port: 7777},
	} {
		h, p, err := ParseDialTarget(raw, 7777)
		if (err != nil) != want.err || !want.err && (h != want.host || p != want.port) {
			t.Errorf("%q: %q %d %v", raw, h, p, err)
		}
	}
}

func TestHostnameOr(t *testing.T) {
	if HostnameOr("x") == "" {
		t.Fatal("no name")
	}
	was := hostname
	defer func() { hostname = was }()
	hostname = func() (string, error) { return "", errors.New("no name") }
	if HostnameOr("x") != "x" {
		t.Fatal("the default not taken")
	}
}

// In one process: a second lock of the same file is refused (flock is a
// file description's); no file: none; one that cannot be made: a warning.
func TestLockConfig(t *testing.T) {
	if release, err := LockConfig(""); err != nil {
		t.Fatal(err)
	} else {
		release()
	}
	cfg := filepath.Join(t.TempDir(), "config.json")
	release, err := LockConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LockConfig(cfg); err == nil || !strings.Contains(err.Error(), "another Say") {
		t.Fatalf("a second lock: %v", err)
	}
	release()
	if r, err := LockConfig(filepath.Join(t.TempDir(), "no", "such", "config.json")); err != nil {
		t.Fatal(err) // warned, not refused
	} else {
		r()
	}
	was := flock
	defer func() { flock = was }()
	flock = func(int, int) error { return unix.EBADF }
	if _, err := lockFile(cfg + ".lock"); !errors.Is(err, unix.EBADF) {
		t.Fatalf("the system's error: %v", err)
	}
	_ = os.Remove(cfg + ".lock")
}
