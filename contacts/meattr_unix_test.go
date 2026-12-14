//go:build darwin || linux || freebsd || netbsd

package contacts

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

// The marks are user.* on every system, so a file carried to another
// keeps them; one under the old name (macOS before) is renamed when read.
func TestAttrNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "me.vcf")
	os.WriteFile(path, []byte("BEGIN:VCARD\nEND:VCARD\n"), 0o644)
	if err := setMe(path, "UID1"); err == errNoAttr {
		t.Skip("no extended attributes here")
	}
	buf := make([]byte, 64)
	if n, err := unix.Getxattr(path, "user.me", buf); err != nil || string(buf[:n]) != "UID1" {
		t.Fatalf("user.me: %q %v", buf[:max(n, 0)], err)
	}
	if err := clearMe(path); err != nil {
		t.Fatal(err)
	}
	if _, ok := getMe(path); ok {
		t.Fatal("mark not cleared")
	}
	if runtime.GOOS != "darwin" {
		return // only macOS took a name without user.
	}
	if err := unix.Setxattr(path, "me", []byte("OLD"), 0); err != nil {
		t.Fatal(err)
	}
	if uid, ok := getMe(path); !ok || uid != "OLD" {
		t.Fatalf("old mark: %q %v", uid, ok)
	}
	if _, err := unix.Getxattr(path, "me", nil); err == nil {
		t.Error("old name kept")
	}
	if n, err := unix.Getxattr(path, "user.me", buf); err != nil || string(buf[:n]) != "OLD" {
		t.Errorf("not renamed: %v", err)
	}
}
