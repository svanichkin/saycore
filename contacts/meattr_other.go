//go:build !darwin && !linux && !windows && !freebsd && !netbsd

package contacts

func readAttr(path, name string) (string, bool) { return "", false }
func writeAttr(path, name, value string) error  { return errNoAttr }
func removeAttr(path, name string) error        { return nil }
