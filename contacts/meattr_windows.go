//go:build windows

package contacts

import (
	"errors"
	"os"
)

// An attribute is an alternate data stream of the file (NTFS): file.vcf:me.
func stream(path, name string) string { return path + ":" + name }

// getAttr reads a file's attribute (false: it has none).
func getAttr(path, name string) (string, bool) {
	b, err := os.ReadFile(stream(path, name))
	if err != nil {
		return "", false
	}
	return string(b), true
}

func setAttr(path, name, value string) error {
	if err := os.WriteFile(stream(path, name), []byte(value), 0o644); err != nil {
		return errNoAttr
	}
	return nil
}

func clearAttr(path, name string) error {
	if err := os.Remove(stream(path, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
