package contacts

import (
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
)

// Where the contacts are when nothing was chosen: the system's address
// book where there is one (macOS: Contacts), else the folder where the
// system keeps contacts or, where it keeps none, where they are usually
// kept. The choice is not written to the settings: only what the user
// chose is.

// fixed is the only folder of cards where an app has its own (a phone's
// app: its Documents/Contacts); nil: any.
var fixed atomic.Pointer[string]

// FixFolder makes dir the only folder of cards: no other is chosen (the
// system's book still may be), and one chosen before is not used (a
// phone's app moves its own folder between installs). "": any again.
func FixFolder(dir string) {
	if dir == "" {
		fixed.Store(nil)
		return
	}
	fixed.Store(&dir)
}

// FolderFixed reports whether the folder of cards is the app's own.
func FolderFixed() bool { return fixed.Load() != nil }

// goos is the system Say runs on (a test's own).
var goos = runtime.GOOS

// DefaultFolder is the folder of cards when nothing was chosen (made when
// a card is first written to it).
func DefaultFolder() string {
	if d := fixed.Load(); d != nil {
		if f := far.Load(); f != nil {
			return farCopy(*d, f.key)
		}
		return *d
	}
	home, _ := os.UserHomeDir()
	switch goos {
	case "windows":
		return filepath.Join(home, "Contacts") // the Contacts folder Windows gives every user
	case "plan9":
		if h := os.Getenv("home"); h != "" {
			home = h
		}
		return filepath.Join(home, "lib", "contacts")
	case "darwin":
		if dir, err := os.UserConfigDir(); err == nil {
			return filepath.Join(dir, "say", "contacts") // without the Contacts book's access
		}
	}
	// Linux and the BSDs: a folder of cards as vdirsyncer and khard keep it.
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "contacts")
	}
	return filepath.Join(home, ".local", "share", "contacts")
}

// sourceLocked is where the contacts are now: "os" or "" (the folder,
// dirLocked).
func (s *Store) sourceLocked() string {
	if s.sys.chosen { // never by default; no access any more: the folder
		if s.settings.Source == "os" && s.sys.available() && s.sys.status() == Granted {
			return "os"
		}
		return ""
	}
	if s.settings.Source != "" || s.settings.Dir != "" {
		return s.settings.Source
	}
	if s.sys.available() && s.sys.status() != Denied {
		return "os"
	}
	return ""
}

// dirLocked is the folder of cards: chosen, else DefaultFolder.
func (s *Store) dirLocked() string {
	if FolderFixed() {
		return DefaultFolder()
	}
	if s.settings.Dir != "" {
		return s.settings.Dir
	}
	return DefaultFolder()
}

// Access to the system's address book, as the system has it now.
const (
	NotAsked = iota
	Granted
	Denied
)
