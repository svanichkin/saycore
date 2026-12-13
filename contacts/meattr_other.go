//go:build !darwin && !linux && !windows && !freebsd && !netbsd

package contacts

func getAttr(path, name string) (string, bool) { return "", false }
func setAttr(path, name, value string) error   { return errNoAttr }
func clearAttr(path, name string) error        { return nil }
