package contacts

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

// fakeBook is a system's address book for the tests (never the user's).
type fakeBook struct {
	mu      sync.Mutex
	status  int
	grant   bool // what asking for access gets
	people  []osPerson
	family  bool
	readErr error
	errText string // the book's own error, with what it read
	me      string
	meErr   error
	written []osPerson
	writeTo func(in osPerson) ([]byte, error) // nil: kept, a new id for a new card
	photos  map[string][]byte
	changed func()
	n       int
}

// useBook puts f in place of the system's book for the test.
func useBook(t *testing.T, f *fakeBook) {
	t.Helper()
	was := sys
	t.Cleanup(func() { sys = was })
	sys.available = func() bool { return true }
	sys.status = func() int { f.mu.Lock(); defer f.mu.Unlock(); return f.status }
	sys.access = func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.grant {
			f.status = Granted
		} else {
			f.status = Denied
		}
		return f.grant
	}
	sys.read = func() ([]byte, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.readErr != nil {
			return nil, f.readErr
		}
		return json.Marshal(osBookData{People: f.people, FamilyFirst: f.family, Timing: "1ms", Error: f.errText})
	}
	sys.me = func() (string, error) { f.mu.Lock(); defer f.mu.Unlock(); return f.me, f.meErr }
	sys.write = func(in []byte) ([]byte, error) {
		var op osPerson
		if err := json.Unmarshal(in, &op); err != nil {
			return nil, err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.written = append(f.written, op)
		if f.writeTo != nil {
			return f.writeTo(op)
		}
		if op.ID == "" {
			f.n++
			op.ID = "new" + strconv.Itoa(f.n)
			f.people = append(f.people, op)
		} else {
			for i := range f.people {
				if f.people[i].ID == op.ID {
					op.Photo = f.people[i].Photo
					f.people[i] = op
				}
			}
		}
		return json.Marshal(map[string]string{"id": op.ID})
	}
	sys.photo = func(id string) []byte { f.mu.Lock(); defer f.mu.Unlock(); return f.photos[id] }
	sys.watch = func(changed func()) func() {
		f.mu.Lock()
		f.changed = changed
		f.mu.Unlock()
		return func() {}
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

var bookPeople = []osPerson{
	{ID: "A", Given: "Ann", Family: "Lee", Photo: true,
		URL: []osURL{{Label: "_$!<Home>!$_", URL: "say:[201::1]"}, {URL: "https://x.org"}},
		IM:  []osIM{{Label: "phone", Service: "Say", User: "say://[201::2]:7001"}, {Service: "Skype", User: "ann"}, {Service: "say", User: "nonsense"}}},
	{ID: "B", Name: "Acme", IM: []osIM{{Service: "Other", User: "say:201::3"}}},
	{ID: "ME", Given: "Me"},
}

func TestLoadOS(t *testing.T) {
	f := &fakeBook{people: bookPeople, family: true}
	useBook(t, f)
	b, err := LoadOS()
	if err != nil || !b.System() || len(b.All) != 3 {
		t.Fatalf("%v %+v", err, b)
	}
	a := b.ByUID("A")
	if a.Name() != "Lee Ann" || len(a.Devices) != 2 || a.Devices[0].Label != "home" || a.Devices[1].Port != 7001 || a.PhotoTag() == "" {
		t.Fatalf("Ann %+v %q", a, a.Name())
	}
	if c := b.ByUID("B"); c.Name() != "Acme" || len(c.Devices) != 1 {
		t.Fatalf("the company %+v", c)
	}
	f.errText = "half read"
	if _, err := LoadOS(); err == nil {
		t.Fatal("the book's error not told")
	}
	f.readErr = ErrNoAccess
	if b, err := LoadOS(); err == nil || !b.System() {
		t.Fatal("no access, and read")
	}
	f.readErr = nil
	was := sys.read
	sys.read = func() ([]byte, error) { return []byte("{"), nil }
	if _, err := LoadOS(); err == nil {
		t.Fatal("a broken answer read")
	}
	sys.read = was
	if id, err := SystemMe(); id != "" || err != nil {
		t.Fatal(id, err)
	}
}

func TestSaveOS(t *testing.T) {
	f := &fakeBook{}
	useBook(t, f)
	jpg := []byte{1, 2, 3}
	p := &Person{Given: "Bo", Devices: []Device{{Label: "home", Host: "201::1", Port: 7777}}}
	p.SetPhoto(jpg)
	if err := sys.save(p); err != nil || p.UID != "new1" || !p.osPhoto || p.photoTag == "" {
		t.Fatalf("%v %+v", err, p)
	}
	if w := f.written[0]; len(w.URL) != 1 || w.URL[0].URL != "say://[201::1]" || w.Image == nil {
		t.Fatalf("written %+v", w)
	}
	// saved through a linked card: both ids drawn anew
	f.writeTo = func(osPerson) ([]byte, error) { return []byte(`{"id":"linked"}`), nil }
	p.SetPhoto(jpg)
	if err := sys.save(p); err != nil || p.UID != "linked" {
		t.Fatalf("%v %+v", err, p)
	}
	empty := []byte{}
	p.newPhoto = &empty // the picture taken off
	if err := sys.save(p); err != nil || p.osPhoto || p.photoTag != "" {
		t.Fatalf("%v %+v", err, p)
	}
	for name, w := range map[string]func(osPerson) ([]byte, error){
		"refused":  func(osPerson) ([]byte, error) { return nil, errors.New("no") },
		"broken":   func(osPerson) ([]byte, error) { return []byte("{"), nil },
		"an error": func(osPerson) ([]byte, error) { return []byte(`{"error":"locked"}`), nil },
	} {
		f.writeTo = w
		if err := sys.save(&Person{Given: "X"}); err == nil {
			t.Errorf("%s: saved", name)
		}
		if err := SystemBook().Save(&Person{Given: "X"}); err == nil {
			t.Errorf("%s: the book saved", name)
		}
	}
	f.writeTo = nil
	if err := SystemBook().Save(&Person{Given: "Y"}); err != nil {
		t.Fatal(err)
	}
}

// The system's book where the contacts are: by default once access is
// granted, read aside, our card the system's own, changes followed.
func TestStoreSystem(t *testing.T) {
	f := &fakeBook{status: NotAsked, grant: true, people: append([]osPerson(nil), bookPeople...), me: "ME",
		photos: map[string][]byte{"A": {9}}}
	useBook(t, f)
	conf := filepath.Join(t.TempDir(), "c-contacts.json")
	s := NewStore(conf, "", "laptop", 7777, func() {})
	if sn := s.Snapshot(); !sn.NeedAccess || sn.Source != "os" || !sn.Ready || len(sn.All) != 0 {
		t.Fatalf("before access %+v", sn)
	}
	s.SetSelf("200::1")
	s.AskAccess()
	eventually(t, "the book read, our card the system's", func() bool {
		sn := s.Snapshot()
		return sn.Ready && sn.SystemMe && sn.Me != nil && sn.Me.Has("200::1") && len(sn.People) == 2
	})
	s.AskAccess() // asked already: nothing
	if s.Photo("A") == nil || s.Photo("B") != nil || s.Photo("none") != nil {
		t.Fatal("the pictures")
	}

	// the book changed outside: read again once the changes settle
	f.mu.Lock()
	f.people = append(f.people, osPerson{ID: "C", Given: "Cy", URL: []osURL{{URL: "say:[201::9]"}}})
	changed := f.changed
	f.mu.Unlock()
	changed()
	changed()
	eventually(t, "Cy read", func() bool { return s.Snapshot().ByUID("C") != nil })

	// another card taken as ours: kept in the settings
	if err := s.TakeAsMe("C"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.me = ""
	f.mu.Unlock()
	s.mu.Lock()
	s.sysMe = ""
	s.readLocked()
	s.mu.Unlock()
	eventually(t, "Cy ours", func() bool { sn := s.Snapshot(); return sn.Me != nil && sn.Me.UID == "C" && !sn.SystemMe })

	// a card made elsewhere loses only its Say addresses
	if err := s.Remove("A"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Ann without Say", func() bool { a := s.Snapshot().ByUID("A"); return a != nil && len(a.Devices) == 0 })

	// the folder chosen, then the system's book again
	dir := filepath.Join(t.TempDir(), "cards")
	if err := s.UseFolder(dir); err != nil {
		t.Fatal(err)
	}
	if sn := s.Snapshot(); sn.Source != "" || sn.Dir != dir || !sn.Chosen {
		t.Fatalf("the folder %+v", sn)
	}
	if err := s.UseSystem(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the system's again", func() bool { sn := s.Snapshot(); return sn.Source == "os" && sn.Ready })
	f.grant, f.status = false, Denied
	if err := s.UseSystem(); err != ErrNoAccess {
		t.Fatalf("no access: %v", err)
	}
}

// Asked and refused: the folder by default; the book not read, or read
// late, or our card not known.
func TestStoreSystemEdges(t *testing.T) {
	f := &fakeBook{status: NotAsked}
	useBook(t, f)
	s := NewStore(filepath.Join(t.TempDir(), "c.json"), "", "laptop", 7777, nil)
	s.AskAccess()
	if sn := s.Snapshot(); sn.Source != "" || sn.NeedAccess {
		t.Fatalf("refused %+v", sn)
	}

	f.status, f.readErr, f.meErr = Granted, errors.New("busy"), errors.New("busy")
	s = NewStore(filepath.Join(t.TempDir(), "c.json"), "", "laptop", 7777, nil)
	eventually(t, "read, with nothing", func() bool { return s.Snapshot().Ready })
	if s.Snapshot().Me != nil {
		t.Fatal("our card with no book")
	}

	// read again while the first reading goes on: the first one's dropped
	s.mu.Lock()
	old := s.loads - 1
	s.mu.Unlock()
	s.readSystem(old)
}

// The system's book connected over a folder: our card taken there at once
// (to the card of the same name) and ours, its About kept aside; the
// others when asked, each to the card of its name, else a new one; the
// folder's files stay.
func TestConnectSystem(t *testing.T) {
	f := &fakeBook{status: NotAsked, grant: true, people: []osPerson{{ID: "os1", Given: "Bob", Family: "Smith"}, {ID: "os2", Given: "Me", Family: "Test"}}}
	useBook(t, f)
	dir := t.TempDir()
	write := func(name, card string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(card), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("bob.vcf", "BEGIN:VCARD\nVERSION:3.0\nUID:BOB\nN:Smith;Bob;;;\nFN:Bob Smith\nBDAY:1980-01-02\nitem1.URL:say:[201::1]\nEND:VCARD\n")
	write("carol.vcf", "BEGIN:VCARD\nVERSION:3.0\nUID:CAROL\nN:;Carol;;;\nFN:Carol\nitem1.URL:say:[203::1]\nEND:VCARD\n")
	s := NewStore(filepath.Join(t.TempDir(), "s.json"), dir, "laptop", 7001, nil)
	s.SetSelf("200::9")
	if _, err := s.CreateMe("", func(p *Person) { p.Given, p.Family, p.About, p.Birthday = "Me", "Test", "about me", "--03-04" }); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().Me == nil {
		t.Skip("no extended attributes: no card of ours in a folder")
	}
	others, err := s.ConnectSystem()
	if err != nil || others != 2 {
		t.Fatalf("connected: %d others, %v", others, err)
	}
	eventually(t, "our card in the book", func() bool {
		me := s.Snapshot().Me
		return me != nil && me.UID == "os2" && me.Has("200::9") && me.About == "about me" && me.Birthday == "--03-04"
	})
	if sn := s.Snapshot(); sn.Source != "os" || len(sn.People) != 0 {
		t.Fatalf("before the others are moved: %s, %d people", sn.Source, len(sn.People))
	}
	moved, err := s.MoveFolder()
	if err != nil || moved != 2 {
		t.Fatalf("moved %d: %v", moved, err)
	}
	eventually(t, "the others in the book", func() bool {
		sn := s.Snapshot()
		bob := sn.ByUID("os1")
		return len(sn.All) == 3 && bob != nil && bob.Has("201::1") && bob.Birthday == "1980-01-02" && len(sn.People) == 2
	})
	if _, err := os.Stat(filepath.Join(dir, "bob.vcf")); err != nil {
		t.Fatal("the folder's file went")
	}
	f.grant, f.status = false, Denied
	if _, err := s.ConnectSystem(); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("no access: %v", err)
	}
}

// From the system's book to a folder with no card of ours: ours goes along
// (its names, About, picture), not one of the computer's name made; a
// folder that has ours keeps it.
func TestFolderTakesMe(t *testing.T) {
	f := &fakeBook{status: NotAsked, grant: true, people: []osPerson{{ID: "os2", Given: "Me", Family: "Test", Photo: true}}, photos: map[string][]byte{"os2": {9}}}
	useBook(t, f)
	s := NewStore(filepath.Join(t.TempDir(), "s.json"), "", "laptop", 7001, nil)
	s.SetSelf("200::9")
	if err := s.Welcome(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConnectSystem(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the book", func() bool { sn := s.Snapshot(); return sn.Ready && sn.ByUID("os2") != nil })
	if err := s.TakeAsMe("os2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update("os2", func(p *Person) { p.About = "about me" }); err != nil {
		t.Fatal(err)
	}
	eventually(t, "ours", func() bool { me := s.Snapshot().Me; return me != nil && me.About == "about me" })
	pic := s.Photo("os2")
	dir := filepath.Join(t.TempDir(), "cards")
	if err := s.UseFolder(dir); err != nil {
		t.Fatal(err)
	}
	sn := s.Snapshot()
	if len(sn.All) != 1 || sn.All[0].Name() != "Me Test" {
		t.Fatalf("the folder: %d cards", len(sn.All))
	}
	if sn.Me == nil {
		t.Skip("no extended attributes: no card of ours in a folder")
	}
	if me := sn.Me; me.About != "about me" || !me.Has("200::9") || len(pic) == 0 || string(s.Photo(me.UID)) != string(pic) {
		t.Fatalf("our card: %+v", me)
	}
	uid := sn.Me.UID
	if _, err := s.Update(uid, func(p *Person) { p.Given = "Other" }); err != nil {
		t.Fatal(err)
	}
	if err := s.UseSystem(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the book again", func() bool { sn := s.Snapshot(); return sn.Source == "os" && sn.Me != nil })
	if err := s.UseFolder(dir); err != nil {
		t.Fatal(err)
	}
	if sn := s.Snapshot(); len(sn.All) != 1 || sn.Me == nil || sn.Me.UID != uid || sn.Me.Given != "Other" {
		t.Fatalf("the folder's own: %+v", sn.Me)
	}
}
