//go:build !(darwin && cgo) && !((linux && !android) || freebsd || netbsd)

package contacts

import "time"

var accessTook time.Duration

// systemBook: none Say reaches by itself here (Windows keeps its book for
// Store apps; Android's is reached by the app: SetSystemBook).
func systemBook() osBook {
	return osBook{
		available: func() bool { return false },
		status:    func() int { return Denied },
		access:    func() bool { return false },
		read:      func() ([]byte, error) { return nil, ErrNoAccess },
		me:        func() (string, error) { return "", ErrNoAccess },
		write:     func([]byte) ([]byte, error) { return nil, ErrNoAccess },
		photo:     func(string) []byte { return nil },
		watch:     func(func()) (stop func()) { return func() {} },
	}
}
