package contacts

import (
	"sync"
)

// AppBook is a system's address book reached by the app, not by Say itself
// (Android's: its own code asks for it, reads and writes it). The cards
// are JSON, as osbook.go has them: Read gives {"people": […],
// "family_first", "error"}, Write takes one of the people (no id: a new
// card; "image" only when the picture changes, base64, empty: none) and
// gives {"id", "error"}.
type AppBook interface {
	Status() int // NotAsked, Granted, Denied, asking nothing
	Ask() bool   // asks the user, waits for the answer
	Read() string
	Write(card string) string
	Photo(id string) []byte
	Follow(on bool) // AppBookChanged to be called when the book changes
}

var appBook struct {
	sync.Mutex
	changed func()
}

// SetSystemBook makes b the system's address book, before the store is
// made (NewStore). It is used only once the user chose it.
func SetSystemBook(b AppBook) {
	sys = osBook{
		available: func() bool { return true },
		status:    b.Status,
		access:    func() bool { return b.Status() == Granted || b.Ask() },
		read: func() ([]byte, error) {
			if b.Status() != Granted {
				return nil, ErrNoAccess
			}
			return []byte(b.Read()), nil
		},
		me: func() (string, error) { return "", nil }, // apps are told none
		write: func(in []byte) ([]byte, error) {
			if b.Status() != Granted {
				return nil, ErrNoAccess
			}
			return []byte(b.Write(string(in))), nil
		},
		photo: func(id string) []byte {
			if b.Status() != Granted {
				return nil
			}
			return b.Photo(id)
		},
		watch: func(changed func()) (stop func()) {
			appBook.Lock()
			appBook.changed = changed
			appBook.Unlock()
			b.Follow(true)
			return func() {
				b.Follow(false)
				appBook.Lock()
				appBook.changed = nil
				appBook.Unlock()
			}
		},
		notes:  true,
		chosen: true,
	}
}

// AppBookChanged: the app's book changed, by whatever program.
func AppBookChanged() {
	appBook.Lock()
	f := appBook.changed
	appBook.Unlock()
	if f != nil {
		go f() // aside: our own write may be what changed it, under the store's lock
	}
}
