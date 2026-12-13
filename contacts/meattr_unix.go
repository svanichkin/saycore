//go:build darwin || linux || freebsd || netbsd

package contacts

import (
	"runtime"

	"golang.org/x/sys/unix"
)

func attrName(name string) string {
	if runtime.GOOS != "darwin" {
		return "user." + name
	}
	return name
}

// getAttr reads a file's attribute (false: it has none).
func getAttr(path, name string) (string, bool) {
	n, err := unix.Getxattr(path, attrName(name), nil) // its size
	if err != nil || n < 0 {
		return "", false
	}
	if n == 0 {
		return "", true
	}
	buf := make([]byte, n)
	if n, err = unix.Getxattr(path, attrName(name), buf); err != nil || n < 0 {
		return "", false
	}
	return string(buf[:n]), true
}

func setAttr(path, name, value string) error {
	if err := unix.Setxattr(path, attrName(name), []byte(value), 0); err != nil {
		if err == unix.ENOTSUP || err == unix.EOPNOTSUPP {
			return errNoAttr
		}
		return err
	}
	return nil
}

func clearAttr(path, name string) error {
	if err := unix.Removexattr(path, attrName(name)); err != nil {
		if _, ok := getAttr(path, name); ok {
			return err
		}
	}
	return nil
}
