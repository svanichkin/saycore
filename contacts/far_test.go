package contacts

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// farTree is a folder chosen in the system, for the tests.
type farTree struct {
	mu    sync.Mutex
	files map[string][]byte
	mod   map[string]int64
	clock int64
	gone  bool // not reached
	blind bool // no times told
}

func newFarTree() *farTree {
	return &farTree{files: map[string][]byte{}, mod: map[string]int64{}, clock: 1000}
}

func (f *farTree) put(name, data string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock++
	f.files[name], f.mod[name] = []byte(data), f.clock
}

func (f *farTree) get(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.files[name])
}

func (f *farTree) List() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone {
		return "", errors.New("not reached")
	}
	fs := []farFile{}
	for n, d := range f.files {
		m := f.mod[n]
		if f.blind {
			m = 0
		}
		fs = append(fs, farFile{n, int64(len(d)), m})
	}
	b, _ := json.Marshal(fs)
	return string(b), nil
}

func (f *farTree) Read(name string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return d, nil
}

func (f *farTree) Write(name string, data []byte) error { f.put(name, string(data)); return nil }

func (f *farTree) Delete(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files, name)
	return nil
}

func farCard(uid, given, host string) string {
	return "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + uid + "\r\nN:;" + given + ";;;\r\nFN:" + given + "\r\nURL:say:[" + host + "]\r\nEND:VCARD\r\n"
}

func TestMirror(t *testing.T) {
	for _, blind := range []bool{false, true} {
		f := newFarTree()
		f.blind = blind
		f.put("Ann.vcf", "ann")
		f.put("note.txt", "not a card")
		near := filepath.Join(t.TempDir(), "c")
		m := newMirror("k", near, f)
		here := func(name string) string { b, _ := os.ReadFile(filepath.Join(near, name)); return string(b) }
		sync := func() {
			t.Helper()
			if err := m.sync(); err != nil {
				t.Fatal(err)
			}
		}
		sync()
		if here("Ann.vcf") != "ann" || here("note.txt") != "" {
			t.Fatal("not taken")
		}
		// Written in Say, made in Say.
		os.WriteFile(filepath.Join(near, "Ann.vcf"), []byte("ann, by Say"), 0o644)
		os.WriteFile(filepath.Join(near, "Bob.vcf"), []byte("bob"), 0o644)
		sync()
		if f.get("Ann.vcf") != "ann, by Say" || f.get("Bob.vcf") != "bob" {
			t.Fatal("not given", f.files)
		}
		// Written there (kept across a start of Say).
		f.put("Ann.vcf", "ann, by them")
		m = newMirror("k", near, f)
		sync()
		if here("Ann.vcf") != "ann, by them" || here("Bob.vcf") != "bob" {
			t.Fatal("their change not taken")
		}
		// Deleted there, deleted here.
		f.Delete("Ann.vcf")
		sync()
		if here("Ann.vcf") != "" || f.get("Ann.vcf") != "" {
			t.Fatal("deleted there, and here still")
		}
		f.put("Cat.vcf", "cat")
		sync()
		os.Remove(filepath.Join(near, "Cat.vcf"))
		sync()
		if f.get("Cat.vcf") != "" || here("Cat.vcf") != "" || here("Bob.vcf") != "bob" {
			t.Fatal("deleted in Say, and there still")
		}
		// Not reached: nothing deleted; empty all at once: written again.
		f.gone = true
		if m.sync() == nil || here("Bob.vcf") != "bob" {
			t.Fatal("a folder not reached")
		}
		f.gone = false
		f.Delete("Bob.vcf")
		sync()
		if here("Bob.vcf") != "bob" || f.get("Bob.vcf") != "bob" {
			t.Fatal("an empty folder took the cards away")
		}
	}
}

func TestUseFar(t *testing.T) {
	was := sys
	t.Cleanup(func() { sys = was; FixFolder(""); far.Store(nil) })
	sys.available = func() bool { return false }
	dir := t.TempDir()
	own := filepath.Join(dir, "Contacts")
	FixFolder(own)
	path := filepath.Join(dir, "c.json")
	s := NewStore(path, "", "phone", 7777, nil)
	s.SetSelf("201::9")
	if err := s.Welcome(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateMe("", func(p *Person) { p.Given = "Me" }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update("", func(p *Person) { p.Given = "Own"; p.Devices = []Device{{Host: "201::5", Port: 7777}} }); err != nil {
		t.Fatal(err)
	}
	f := newFarTree()
	f.gone = true
	if s.UseFar("k", f) == nil || s.Snapshot().Dir != own {
		t.Fatal("a folder not reached used")
	}
	f.gone = false
	f.put("Ann.vcf", farCard("ANN", "Ann", "201::1"))
	if err := s.UseFar("k", f); err != nil {
		t.Fatal(err)
	}
	sn := s.Snapshot()
	if len(sn.People) != 1 || sn.People[0].UID != "ANN" || sn.Me == nil || sn.Me.Given != "Me" || sn.Dir == own {
		t.Fatalf("%+v", sn)
	}
	eventually(t, "our card there", func() bool { return f.get("Me.vcf") != "" })
	if s.HistoryDir() != filepath.Join(own, historyFolder) {
		t.Fatal("the history moved", s.HistoryDir())
	}
	// Say's write goes there; theirs comes when Say is returned to.
	if _, err := s.Update("ANN", func(p *Person) { p.Nick = "Annie" }); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the nickname there", func() bool { return len(f.get("Ann.vcf")) > len(farCard("ANN", "Ann", "201::1")) })
	f.put("Bob.vcf", farCard("BOB", "Bob", "201::2"))
	s.SyncFar()
	eventually(t, "Bob here", func() bool { return s.Snapshot().ByUID("BOB") != nil })
	// The next start is there at once.
	SetFarFolder("k", f)
	s2 := NewStore(path, "", "phone", 7777, nil)
	if s2.Snapshot().ByUID("BOB") == nil || s2.Snapshot().Me == nil {
		t.Fatal("not kept")
	}
	// The app's own again: as it was.
	near := s.Snapshot().Dir
	if err := s.UseFar("", nil); err != nil {
		t.Fatal(err)
	}
	if sn := s.Snapshot(); sn.Dir != own || len(sn.People) != 1 || sn.People[0].Given != "Own" || sn.Me == nil {
		t.Fatalf("%+v", sn)
	}
	if _, err := os.Stat(near); err == nil {
		t.Fatal("the copy left")
	}
	time.Sleep(2 * farSettle)
	if f.get("Bob.vcf") == "" || f.get("Me.vcf") == "" {
		t.Fatal("the folder's cards deleted with the copy")
	}
}

// givenBook is an app's book for the tests: AppBook over the fake's.
type givenBook struct {
	f      *fakeBook
	asked  int
	follow bool
}

func (g *givenBook) Status() int { g.f.mu.Lock(); defer g.f.mu.Unlock(); return g.f.status }
func (g *givenBook) Ask() bool {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	g.asked++
	if g.f.grant {
		g.f.status = Granted
	}
	return g.f.grant
}
func (g *givenBook) Read() string {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	b, _ := json.Marshal(osBookData{People: g.f.people})
	return string(b)
}
func (g *givenBook) Write(card string) string {
	g.f.mu.Lock()
	defer g.f.mu.Unlock()
	var op osPerson
	_ = json.Unmarshal([]byte(card), &op)
	if op.ID == "" {
		op.ID = "new"
		g.f.people = append(g.f.people, op)
	} else {
		for i := range g.f.people {
			if g.f.people[i].ID == op.ID {
				g.f.people[i] = op
			}
		}
	}
	return `{"id":"` + op.ID + `"}`
}
func (g *givenBook) Photo(string) []byte { return []byte("jpeg") }
func (g *givenBook) Follow(on bool)      { g.follow = on }

func TestSystemBookGiven(t *testing.T) {
	was := sys
	t.Cleanup(func() { sys = was })
	g := &givenBook{f: &fakeBook{status: NotAsked, people: []osPerson{{ID: "A", Given: "Ann", Note: "hers", Photo: true, URL: []osURL{{Label: "home", URL: "say:[201::1]"}}}}}}
	SetSystemBook(g)
	dir := t.TempDir()
	s := NewStore(filepath.Join(dir, "c.json"), "", "phone", 7777, nil)
	// Never by default, never asked for by itself.
	if sn := s.Snapshot(); sn.Source != "" || sn.NeedAccess || g.asked != 0 {
		t.Fatalf("the book by default: %+v", sn)
	}
	if _, err := s.ConnectSystem(); err == nil || g.asked != 1 {
		t.Fatal("refused, and connected")
	}
	g.f.mu.Lock()
	g.f.grant = true
	g.f.mu.Unlock()
	if err := s.UseFolder(filepath.Join(dir, "f")); err != nil {
		t.Fatal(err)
	}
	s.SetSelf("201::9")
	if _, err := s.CreateMe("", func(p *Person) { p.Given, p.About = "Me", "of mine" }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConnectSystem(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "read", func() bool { return s.Snapshot().ByUID("A") != nil && s.Snapshot().Me != nil })
	sn := s.Snapshot()
	if sn.Source != "os" || sn.ByUID("A").About != "hers" || sn.Me.About != "of mine" || len(s.settings.Notes) != 0 || !g.follow {
		t.Fatalf("%+v notes %v", sn, s.settings.Notes)
	}
	if string(s.Photo("A")) != "jpeg" {
		t.Fatal("no picture")
	}
	// Our card's id another now: found by this Say's address.
	s.mu.Lock()
	s.settings.Me = "gone"
	me := s.meLocked()
	s.mu.Unlock()
	if me != "new" {
		t.Fatal("our card lost", me)
	}
	// The access taken back: the folder.
	g.f.mu.Lock()
	g.f.status = Denied
	g.f.mu.Unlock()
	s.mu.Lock()
	s.readLocked()
	s.mu.Unlock()
	if s.Snapshot().Source != "" || s.Snapshot().Me == nil {
		t.Fatal("no access, and the book still")
	}
	AppBookChanged()
}
