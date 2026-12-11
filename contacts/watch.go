package contacts

import (
	"strings"

	"github.com/fsnotify/fsnotify"
)

// watchFolder tells changed whenever a card in dir is written, made,
// removed or renamed, by whatever program: the system's notifications
// (FSEvents/kqueue on macOS and the BSDs, inotify on Linux,
// ReadDirectoryChangesW on Windows; none on Plan 9: an error, and the book
// changes there only by Say's own writes).
// newWatcher is fsnotify's (a test's own).
var newWatcher = fsnotify.NewWatcher

func watchFolder(dir string, changed func()) (stop func(), err error) {
	w, err := newWatcher()
	if err != nil {
		return func() {}, err
	}
	if err := w.Add(dir); err != nil {
		w.Close()
		return func() {}, err
	}
	go func() {
		for range w.Errors { // read, or the watcher waits; nothing to do
		}
	}()
	go func() {
		for ev := range w.Events {
			if strings.HasSuffix(strings.ToLower(ev.Name), ".vcf") {
				go changed() // never holding up the watcher (changed takes the store's lock)
			}
		}
	}()
	return func() { w.Close() }, nil
}
