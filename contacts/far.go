package contacts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A folder of cards chosen in the system where apps get no path to it
// (Android: a tree of documents, reached by the app's own code). Say works
// with a copy of it in the app's own files: what changed there comes as
// Say starts and is returned to (SyncFar), what Say writes goes there at
// once, what is deleted on either side is deleted on the other. The app's
// own folder of cards stays as it was, for when it is chosen again.

// FarFolder is that folder, reached by the app: its files, not those of
// the folders in it.
type FarFolder interface {
	// List is its files, JSON: [{"name", "size", "modified"}], modified in
	// milliseconds (0: not known). An error: not reached now.
	List() (string, error)
	Read(name string) ([]byte, error)
	Write(name string, data []byte) error // made, or written over
	Delete(name string) error
}

type farChosen struct {
	key    string // which folder it is
	folder FarFolder
}

// far is the folder chosen (nil: the app's own).
var far atomic.Pointer[farChosen]

// SetFarFolder: the cards are in that folder (key: which it is), as it was
// chosen before; to be said before the store is made (Store.UseFar after).
func SetFarFolder(key string, f FarFolder) { far.Store(&farChosen{key, f}) }

// farCopy is where the copy of folder key is, beside the app's own folder.
func farCopy(own, key string) string { return own + "-" + sumOf([]byte(key))[:12] }

// farFile is a file of the folder as List tells of it.
type farFile struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
}

// farState is what both sides had when last made alike.
type farState struct {
	Key   string              `json:"key"`
	Files map[string]farAlike `json:"files"`
}

type farAlike struct {
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
	Sum      string `json:"sum"` // of what is in it
}

// mirror keeps the copy near and the folder far alike.
type mirror struct {
	mu    sync.Mutex
	near  string
	far   FarFolder
	state farState
	stop  func()
}

func newMirror(key, near string, f FarFolder) *mirror {
	m := &mirror{near: near, far: f}
	data, err := os.ReadFile(m.path())
	if err == nil {
		err = json.Unmarshal(data, &m.state)
	}
	if err != nil || m.state.Key != key { // none yet
		_ = os.RemoveAll(near)
		m.state = farState{Key: key}
	}
	if m.state.Files == nil {
		m.state.Files = map[string]farAlike{}
	}
	if err := os.MkdirAll(near, 0o755); err != nil {
		log.Printf("[contacts] the folder's copy: %v", err)
	}
	return m
}

func (m *mirror) path() string { return filepath.Join(m.near, ".far.json") }

func isCard(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".vcf") && !strings.ContainsAny(name, `/\`)
}

func sumOf(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func (m *mirror) list() (map[string]farFile, error) {
	s, err := m.far.List()
	if err != nil {
		return nil, err
	}
	var fs []farFile
	if err := json.Unmarshal([]byte(s), &fs); err != nil {
		return nil, err
	}
	files := map[string]farFile{}
	for _, f := range fs {
		if isCard(f.Name) {
			files[f.Name] = f
		}
	}
	return files, nil
}

// sync makes both sides alike. The folder not reached: nothing is done.
func (m *mirror) sync() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	there, err := m.list()
	if err != nil {
		return err
	}
	here := map[string]string{}
	entries, err := os.ReadDir(m.near)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !isCard(e.Name()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(m.near, e.Name()))
		if err != nil {
			return err
		}
		here[e.Name()] = sumOf(data)
	}
	if len(there) == 0 && len(m.state.Files) > 0 {
		// All gone at once: a storage not ready tells the same. The cards
		// are not deleted for it, they go there again.
		log.Printf("[contacts] the folder chosen is empty: its cards are written again")
		clear(m.state.Files)
	}
	names := maps.Clone(here)
	for n := range there {
		names[n] = ""
	}
	for n := range m.state.Files {
		names[n] = ""
	}
	var errs []error
	pushed := map[string]string{} // their sums
	for _, name := range slices.Sorted(maps.Keys(names)) {
		sum, err := m.one(name, there, here)
		if err != nil {
			errs = append(errs, err)
		}
		if sum != "" {
			pushed[name] = sum
		}
	}
	if len(pushed) > 0 { // as the folder has them now
		if there, err = m.list(); err != nil {
			errs = append(errs, err)
		}
		for name, sum := range pushed {
			if f, ok := there[name]; ok {
				m.state.Files[name] = farAlike{f.Size, f.Modified, sum}
			}
		}
	}
	data, _ := json.Marshal(m.state) // strings and numbers: no error
	errs = append(errs, os.WriteFile(m.path(), data, 0o600))
	return errors.Join(errs...)
}

// one makes a file alike on both sides; pushed: its sum, when it was
// written to the folder.
func (m *mirror) one(name string, there map[string]farFile, here map[string]string) (pushed string, err error) {
	f, inFar := there[name]
	sum, inNear := here[name]
	was, known := m.state.Files[name]
	farNew := inFar && (!known || f.Modified == 0 || f.Size != was.Size || f.Modified != was.Modified)
	nearNew := inNear && (!known || sum != was.Sum)
	if farNew && !inNear && known && f.Modified == 0 { // no times told: as it was, or written there since?
		data, err := m.far.Read(name)
		if err != nil {
			return "", err
		}
		farNew = sumOf(data) != was.Sum
	}
	switch {
	case !inFar && !inNear:
		delete(m.state.Files, name)
	case inFar && !inNear && known && !farNew: // deleted in Say
		if err := m.far.Delete(name); err != nil {
			return "", err
		}
		delete(m.state.Files, name)
	case inNear && !inFar && known && !nearNew: // deleted there
		if err := os.Remove(filepath.Join(m.near, name)); err != nil {
			return "", err
		}
		delete(m.state.Files, name)
	case inFar && farNew:
		data, err := m.far.Read(name)
		if err != nil {
			return "", err
		}
		if s := sumOf(data); s != sum {
			if nearNew && m.modified(name) > f.Modified { // written on both sides: the later one stays
				return m.push(name)
			}
			if !nearNew && known && s == was.Sum { // read again, the same (its time not known)
				break
			}
			if err := m.pull(name, data); err != nil {
				return "", err
			}
			sum = s
		}
		m.state.Files[name] = farAlike{f.Size, f.Modified, sum}
	case nearNew:
		return m.push(name)
	}
	return "", nil
}

func (m *mirror) push(name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(m.near, name))
	if err != nil {
		return "", err
	}
	return sumOf(data), m.far.Write(name, data)
}

func (m *mirror) pull(name string, data []byte) error {
	path := filepath.Join(m.near, name)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	keepAttrs(path, tmp)
	return os.Rename(tmp, path)
}

// modified is when Say wrote its copy, milliseconds.
func (m *mirror) modified(name string) int64 {
	st, err := os.Stat(filepath.Join(m.near, name))
	if err != nil {
		return 0
	}
	return st.ModTime().UnixMilli()
}

// farSettle: Say's writes come in bursts, given once they settle.
const farSettle = 200 * time.Millisecond

// mirrorLocked has m keep the copy from now on (nil: none), what Say
// writes given to the folder.
func (s *Store) mirrorLocked(m *mirror) {
	if s.mirror != nil && s.mirror.stop != nil {
		s.mirror.stop()
	}
	s.mirror = m
	if m == nil {
		return
	}
	var mu sync.Mutex
	var settle *time.Timer
	stop, err := watchFolder(m.near, func() {
		mu.Lock()
		defer mu.Unlock()
		if settle != nil {
			settle.Stop()
		}
		settle = time.AfterFunc(farSettle, m.log)
	})
	if err != nil {
		log.Printf("[contacts] changes to the folder's copy are not followed: %v", err)
	}
	m.stop = stop
}

func (m *mirror) log() {
	if err := m.sync(); err != nil {
		log.Printf("[contacts] the folder chosen: %v", err)
	}
}

// SyncFar takes what changed in the folder chosen (Say returned to), and
// gives it what it lacks.
func (s *Store) SyncFar() {
	s.mu.Lock()
	m := s.mirror
	s.mu.Unlock()
	if m != nil {
		m.log()
	}
}

// UseFar makes a folder chosen in the system where the contacts come from
// (key: which it is; f nil: the app's own again). Our card goes there where
// it has none of ours. An error: the folder is not reached, all stays as
// it was.
func (s *Store) UseFar(key string, f FarFolder) error {
	if !FolderFixed() {
		return errors.New("the folder of cards is not the app's own")
	}
	s.mu.Lock()
	was := s.mirror
	s.mu.Unlock()
	if was != nil {
		if err := was.sync(); err != nil { // what Say wrote last
			log.Printf("[contacts] the folder chosen: %v", err)
			was = nil // its copy stays
		}
	}
	var m *mirror
	if f != nil {
		m = newMirror(key, farCopy(*fixed.Load(), key), f)
		if err := m.sync(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var me *Person
	if !s.book.os {
		me = s.book.ByUID(s.book.Me)
	}
	s.mirrorLocked(m)
	if f == nil {
		far.Store(nil)
	} else {
		SetFarFolder(key, f)
	}
	s.settings.Dir, s.settings.Source = "", ""
	if err := s.settings.Save(); err != nil {
		log.Printf("[contacts] settings: %v", err)
	}
	if f != nil && me != nil {
		if err := carryMe(m.near, me, s.self); err != nil {
			log.Printf("[contacts] our card not taken to the folder chosen: %v", err)
		}
	}
	s.readLocked()
	s.watchLocked()
	if was != nil && (m == nil || was.near != m.near) {
		_ = os.RemoveAll(was.near) // the folder has it all
	}
	return nil
}

// carryMe writes our card to a folder that has none of ours, marked so.
func carryMe(dir string, me *Person, self string) error {
	b, err := Load(dir)
	if err != nil {
		return err
	}
	ours := b.ByUID(b.Me)
	if ours == nil {
		ours = b.ByUID(me.UID)
	}
	if ours == nil && self != "" {
		ours, _ = b.ByHost(self)
	}
	if ours == nil {
		ours = me.Clone()
		ours.file = ""
		if err := b.Save(ours); err != nil {
			return err
		}
	}
	if b.Me == ours.UID {
		return nil
	}
	if err := b.SetMe(ours); err != nil && err != errNoAttr {
		return err
	}
	return nil
}
