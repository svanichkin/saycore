//go:build darwin || linux || freebsd || netbsd

package contacts

import "golang.org/x/sys/unix"

// readAttr reads a file's attribute by its full name (false: it has none).
func readAttr(path, name string) (string, bool) {
	n, err := unix.Getxattr(path, name, nil) // its size
	if err != nil || n < 0 {
		return "", false
	}
	if n == 0 {
		return "", true
	}
	buf := make([]byte, n)
	if n, err = unix.Getxattr(path, name, buf); err != nil || n < 0 {
		return "", false
	}
	return string(buf[:n]), true
}

func writeAttr(path, name, value string) error {
	if err := unix.Setxattr(path, name, []byte(value), 0); err != nil {
		if err == unix.ENOTSUP || err == unix.EOPNOTSUPP {
			return errNoAttr
		}
		return err
	}
	return nil
}

func removeAttr(path, name string) error {
	if err := unix.Removexattr(path, name); err != nil {
		if _, ok := readAttr(path, name); ok {
			return err
		}
	}
	return nil
}
