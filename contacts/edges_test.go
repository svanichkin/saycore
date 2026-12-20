package contacts

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fsnotify/fsnotify"
)

// pngOf is a w×h picture, PNG.
func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = byte(i)
	}
	img.Set(0, 0, color.White)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPhotos(t *testing.T) {
	if SquarePhoto(nil) != nil || SquarePhoto([]byte("not a picture")) != nil {
		t.Fatal("a picture of nothing")
	}
	for _, wh := range [][2]int{{40, 20}, {20, 40}} {
		if j := SquarePhoto(pngOf(t, wh[0], wh[1])); len(j) == 0 {
			t.Fatalf("%v: no picture", wh)
		}
	}
	if SquareOf(image.NewRGBA(image.Rect(0, 0, 10, 10))) == nil || SquareOf(image.NewRGBA(image.Rect(0, 0, 0, 0))) != nil {
		t.Fatal("a camera's frame")
	}
	if cutImage(image.NewRGBA(image.Rect(0, 0, 0, 5)), 4, 4) != nil {
		t.Fatal("a cut of nothing")
	}

	for in, want := range map[string]string{
		"PHOTO;ENCODING=b:AQID":             "\x01\x02\x03",
		"PHOTO:data:image/jpeg;base64,AQID": "\x01\x02\x03",
		"PHOTO;ENCODING=b:AQ\r\n IDBA":      "\x01\x02\x03\x04",
		"PHOTO;ENCODING=b:AQIDBA":           "\x01\x02\x03\x04", // unpadded
		"PHOTO;ENCODING=b:AQ ID":            "\x01\x02\x03",
		"PHOTO;ENCODING=b:@@@@":             "",
	} {
		cs := parseCards([]byte("BEGIN:VCARD\r\n" + in + "\r\nEND:VCARD\r\n"))
		if got := string(cs[0].photoData()); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if (&card{}).photoData() != nil {
		t.Fatal("a picture on a card without")
	}

	for p, want := range map[*Person]string{
		{Given: "ann", Family: "lee"}: "AL",
		{fn: "Acme Big Corp"}:         "AB",
		{Nick: "bo"}:                  "B",
		{}:                            "",
	} {
		if got := p.Initials(); got != want {
			t.Errorf("%+v: %q, want %q", p, got, want)
		}
	}
}

func TestVCardEdges(t *testing.T) {
	data := "garbage\nBEGIN:VCARD\n:no name\nN:Sm\\;ith;Bob\nNICKNAME:a,b\\,c\nNOTE:one\\ntwo\n" +
		`X-Q;TYPE="a:b";TYPE=c:v` + "\nTEL;HOME;TYPE=work:1\nEND:VCARD" // the last line unended
	cs := parseCards([]byte(data))
	if len(cs) != 1 {
		t.Fatalf("%d cards", len(cs))
	}
	c := cs[0]
	nProp, _ := propOf(c, "N")
	if n := splitValue(nProp.value); n[0] != "Sm;ith" || n[1] != "Bob" {
		t.Fatalf("N %q", n)
	}
	nick, _ := propOf(c, "NICKNAME")
	if l := splitList(nick.value); len(l) != 2 || l[1] != "b,c" {
		t.Fatalf("nicknames %q", l)
	}
	if note, _ := propOf(c, "NOTE"); unescape(note.value) != "one\ntwo" {
		t.Fatal("a note's line")
	}
	q, ok := propOf(c, "X-Q")
	if !ok || q.value != "v" || q.param("TYPE") != "a:b,c" {
		t.Fatalf("quoted %+v %q", q, q.param("TYPE"))
	}
	tel, _ := propOf(c, "TEL")
	if tel.param("TYPE") != "HOME,work" {
		t.Fatalf("types %q", tel.param("TYPE"))
	}
	var b strings.Builder
	(&card{props: []prop{{name: "NOTE", value: "x" + strings.Repeat("я", 60)}}}).write(&b)
	out := b.String()
	if !strings.Contains(out, "VERSION:3.0") || strings.Contains(out, "�") {
		t.Fatalf("written %q", out)
	}
	for _, l := range strings.Split(out, "\r\n") {
		if len(l) > 75 {
			t.Fatalf("a line of %d", len(l))
		}
	}
	if got := parseCards([]byte(out)); unescape(got[0].get("NOTE")) != "x"+strings.Repeat("я", 60) {
		t.Fatal("folded and read back")
	}
}

func TestBookEdges(t *testing.T) {
	if initial("") != "" || initial(" ann") != "a." {
		t.Fatal("initials")
	}
	if (Device{Host: "201::1", Port: 7777}).Addr() != "[201::1]:7777" {
		t.Fatal("an address")
	}
	if h, p, err := ParseAddr("say:[201::1]:8000"); err != nil || h != "201::1" || p != 8000 {
		t.Fatal(h, p, err)
	}
	if _, ok := deviceOf(prop{name: "X-SAY", value: "nonsense"}); ok {
		t.Fatal("a device of nonsense")
	}

	dir := t.TempDir()
	if b, err := Load(filepath.Join(dir, "none")); err != nil || len(b.All) != 0 {
		t.Fatal("a missing folder is not an empty book")
	}
	file := write(t, dir, "file", "x")
	if _, err := Load(file); err == nil {
		t.Fatal("a file read as a folder")
	}
	if err := os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, "dangling.vcf")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "bob.vcf", bobCard)
	b, err := Load(dir)
	if err != nil || len(b.All) != 1 || b.ByName("nobody") != nil {
		t.Fatalf("%v %+v", err, b)
	}
	if (&Book{os: true}).SetMe(b.All[0]) == nil || b.SetMe(&Person{}) == nil {
		t.Fatal("marked where it cannot be")
	}
	if b.SetMe(&Person{file: filepath.Join(dir, "gone.vcf")}) == nil {
		t.Fatal("a file not there marked")
	}

	// a new card with a picture; one with a name of no file's; numbered
	nb := &Book{Dir: filepath.Join(dir, "new")}
	p := &Person{Given: `a/b:c`}
	p.SetPhoto([]byte{1, 2, 3})
	if err := nb.Save(p); err != nil || p.photoTag == "" || filepath.Base(p.file) != "a_b_c.vcf" {
		t.Fatalf("%v %+v", err, p)
	}
	q := &Person{Given: `a/b:c`}
	if err := nb.Save(q); err != nil || filepath.Base(q.file) != "a_b_c 2.vcf" {
		t.Fatalf("%v %q", err, q.file)
	}
	r := &Person{}
	if err := nb.Save(r); err != nil || filepath.Base(r.file) != "contact.vcf" {
		t.Fatalf("%v %q", err, r.file)
	}
	if err := (&Book{Dir: filepath.Join(file, "x")}).Save(&Person{Given: "x"}); err == nil {
		t.Fatal("a folder made in a file")
	}
	if err := nb.Remove(&Person{}); err != nil {
		t.Fatal("a card never written removed:", err)
	}
	if err := writeFile(filepath.Join(dir, "none.vcf"), "U", "", nil); err != nil {
		t.Fatal("nothing to remove:", err)
	}
	if err := writeFile(filepath.Join(dir, "no", "x.vcf"), "U", "", &card{}); err == nil {
		t.Fatal("written where there is no folder")
	}
}

func TestSettings(t *testing.T) {
	if SettingsPath("/a/c.json") != "/a/c-contacts.json" {
		t.Fatal("the settings' file")
	}
	dir := t.TempDir()
	if _, err := LoadSettings(dir); err == nil {
		t.Fatal("a folder read as settings")
	}
	path := write(t, dir, "s.json", "{")
	if s, err := LoadSettings(path); err == nil || s.Path() != path {
		t.Fatal("broken settings read")
	}
	s := &Settings{path: filepath.Join(dir, "no", "s.json")}
	if s.Ready() || s.Save() == nil {
		t.Fatal("saved where there is no folder")
	}
	s.Noted("", "x")
	s.Noted("U", "201::1")
	if s.Last != "U" || s.LastHost["U"] != "201::1" {
		t.Fatal("noted")
	}
	s.path = dir // a folder: the file not put in its place
	if s.Save() == nil {
		t.Fatal("saved over a folder")
	}
}

func TestDefaultFolder(t *testing.T) {
	was := goos
	t.Cleanup(func() { goos = was })
	t.Setenv("HOME", "/h")
	t.Setenv("home", "")
	t.Setenv("XDG_DATA_HOME", "")
	for os, want := range map[string]string{
		"windows": "/h/Contacts",
		"plan9":   "/h/lib/contacts",
		"linux":   "/h/.local/share/contacts",
	} {
		goos = os
		if got := DefaultFolder(); got != want {
			t.Errorf("%s: %q, want %q", os, got, want)
		}
	}
	goos = "plan9"
	t.Setenv("home", "/p")
	if DefaultFolder() != "/p/lib/contacts" {
		t.Fatal("plan 9's $home")
	}
	goos = "linux"
	t.Setenv("XDG_DATA_HOME", "/x")
	if DefaultFolder() != "/x/contacts" {
		t.Fatal("XDG_DATA_HOME")
	}
}

// A store over a folder: what a menu and a call ask of it.
func TestStoreFolder(t *testing.T) {
	s := testStore(t, map[string]string{"bob.vcf": strings.Replace(bobCard, "VERSION:3.0\n", "VERSION:3.0\nUID:BOB\n", 1)}, "200::1")
	bob := s.Snapshot().People[0]
	if s.NameOf("201::1") != bob.Name() || s.NameOf("209::9") != "" {
		t.Fatal("names")
	}
	if _, p, label := s.PersonOf("[201::2]"); p == nil || label != "phone" {
		t.Fatalf("Bob's phone %v %q", p, label)
	}
	s.Noted("201::2")
	s.Noted("209::9") // no one's
	if d, ok := s.Lookup("bob smith"); !ok || d.Host != "201::2" {
		t.Fatalf("Bob looked up: %+v", d)
	}
	if _, ok := s.Lookup("nobody"); ok {
		t.Fatal("nobody looked up")
	}
	s.SetDisplay(ShowFamilyGiven)
	if s.Snapshot().Display != ShowFamilyGiven {
		t.Fatal("the display")
	}
	s.SetVoiceCall("201::1", true)
	s.SetVoiceCall("201::1", true)
	if !s.VoiceCall("201::1") {
		t.Fatal("a voice call not kept")
	}
	s.SetVoiceCall("201::1", false)
	s.SetPhones(map[string]bool{"201::1": true, "201::2": false})
	s.SetPhones(map[string]bool{"201::1": true}) // nothing new
	s.SetPhones(map[string]bool{"201::1": false})
	if len(s.Phones()) != 0 {
		t.Fatal("phones")
	}

	// our card made at the start; its label; made anew by CreateMe
	if err := s.SetHereLabel("desk"); err != nil {
		t.Fatal(err)
	}
	if d := s.Snapshot().Me.Devices[0]; d.Label != "desk" {
		t.Fatalf("our label %+v", d)
	}
	uid, err := s.CreateMe("", func(p *Person) { p.Given = "Me" })
	if err != nil {
		t.Fatal(err)
	}
	if me := s.Snapshot().Me; me == nil || me.UID != uid || !me.Has("200::1") {
		t.Fatal("the card made ours")
	}
	if _, err := s.CreateMe("gone", func(*Person) {}); err == nil {
		t.Fatal("a card of none made ours")
	}
	if _, err := s.Update("gone", func(*Person) {}); err == nil {
		t.Fatal("a card of none changed")
	}

	// a card Say made goes; a card made elsewhere loses its addresses only
	if err := s.Remove(uid); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().ByUID(uid) != nil {
		t.Fatal("Say's card not deleted")
	}
	if err := s.Remove(bob.UID); err != nil {
		t.Fatal(err)
	}
	if p := s.Snapshot().ByUID(bob.UID); p == nil || len(p.Devices) != 0 {
		t.Fatal("Bob's card deleted, or kept its addresses")
	}
	if s.Remove("gone") == nil {
		t.Fatal("a card of none removed")
	}
	if testStore(t, nil, "").SetHereLabel("x") == nil {
		t.Fatal("labelled with no card of ours")
	}
	if (&Store{}).Snapshot() == nil {
		t.Fatal("no snapshot")
	}
}

// Cards given: in a file, from a call; kept aside where they cannot be.
func TestReceivedEdges(t *testing.T) {
	s := testStore(t, nil, "200::1")
	if _, err := s.ReceivedFile([]byte("nothing")); err == nil {
		t.Fatal("a file of no card")
	}
	if _, err := s.ReceivedFile([]byte("BEGIN:VCARD\nFN:X\nEND:VCARD\n")); err == nil {
		t.Fatal("a card of no address")
	}
	photo := "PHOTO;ENCODING=b:" + b64(pngOf(t, 20, 20))
	from, err := s.ReceivedFile([]byte("BEGIN:VCARD\nFN:Dee\n" + photo + "\nitem1.URL:say:[201::7]\nEND:VCARD\n"))
	if err != nil || from != "201::7" {
		t.Fatal(from, err)
	}
	pd := s.Snapshot().Pending
	if len(pd) != 1 || pd[0].newPhoto == nil {
		t.Fatalf("pending %+v", pd)
	}
	if name, _ := s.Received("201::8", []byte("nothing")); name != "" {
		t.Fatal("named from nothing")
	}
	// confirmed as a new card: the name its given name, the picture its own
	if err := s.Confirm(pd[0], ""); err != nil {
		t.Fatal(err)
	}
	dee := s.Snapshot().People[0]
	if dee.Given != "Dee" || dee.PhotoTag() == "" {
		t.Fatalf("Dee %+v", dee)
	}

	// a known card: a device of someone else's not taken, a label added
	ann := "BEGIN:VCARD\nN:Lee;Ann;;;\nitem1.URL:say:[201::9]\nEND:VCARD\n"
	if _, err := s.Update("", func(p *Person) { p.Given = "Ann"; p.Devices = []Device{{Host: "201::9", Port: 7777}} }); err != nil {
		t.Fatal(err)
	}
	given := "BEGIN:VCARD\nN:Lee;Ann;;;\nitem1.URL:say:[201::9]\nitem1.X-ABLabel:home\nitem2.URL:say:[201::7]\nEND:VCARD\n"
	if name, label := s.Received("201::9", []byte(given)); name == "" || label != "home" {
		t.Fatalf("Ann's %q %q", name, label)
	}
	_ = ann
	if s.Snapshot().ByUID(dee.UID).Has("201::9") {
		t.Fatal("Ann's device given to Dee")
	}

	// a card from a known address that cannot be written: told, not kept
	full := testStore(t, nil, "200::1")
	for i := range maxPending {
		full.pending = append(full.pending, &Pending{From: string(rune('a' + i))})
	}
	if _, err := full.ReceivedFile([]byte("BEGIN:VCARD\nFN:X\nitem1.URL:say:[201::5]\nEND:VCARD\n")); err == nil {
		t.Fatal("a card kept with too many waiting")
	}
	if name, _ := full.Received("201::5", []byte("BEGIN:VCARD\nFN:X\nitem1.URL:say:[201::5]\nEND:VCARD\n")); name != "X" {
		t.Fatal("too many waiting: not named")
	}
	bad := testStore(t, nil, "200::1")
	bad.settings.path = filepath.Join(write(t, t.TempDir(), "f", "x"), "c.json") // pending under a file
	if _, err := bad.ReceivedFile([]byte("BEGIN:VCARD\nFN:X\nitem1.URL:say:[201::5]\nEND:VCARD\n")); err == nil {
		t.Fatal("kept under a file")
	}
	if name, _ := bad.Received("201::5", []byte("BEGIN:VCARD\nFN:X\nitem1.URL:say:[201::5]\nEND:VCARD\n")); name != "X" {
		t.Fatal("not kept: not named")
	}
	if err := s.savePending("not-an-ip", nil); err == nil {
		t.Fatal("a pending card under no address")
	}
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func TestHostName(t *testing.T) {
	was := hostname
	t.Cleanup(func() { hostname = was })
	hostname = func() (string, error) { return "", errors.New("no") }
	if hostName() != "Say" {
		t.Fatal("no name: not Say")
	}
	hostname = func() (string, error) { return "box.local", nil }
	if hostName() != "box" {
		t.Fatal(hostName())
	}
	s := testStore(t, nil, "")
	if !strings.Contains(string(s.MyCard()), "NICKNAME:box") {
		t.Fatal("no card of ours: the computer's name not sent")
	}
}

func propOf(c *card, name string) (prop, bool) {
	for _, p := range c.props {
		if p.name == name {
			return p, true
		}
	}
	return prop{}, false
}

// readOnly makes dir unwritable for the test.
func readOnly(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if f, err := os.CreateTemp(dir, "w"); err == nil { // root writes anyway
		f.Close()
		os.Remove(f.Name())
		t.Skip("written in a read-only folder")
	}
}

// Writes that fail: the settings, the cards, the folder.
func TestStoreFailures(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "no", "c.json")
	s := testStore(t, map[string]string{"bob.vcf": strings.Replace(bobCard, "VERSION:3.0\n", "VERSION:3.0\nUID:BOB\n", 1)}, "200::1")
	s.settings.path = gone // the settings not kept: told, and on
	s.SetDisplay(ShowNick)
	s.Noted("201::1")
	s.SetVoiceCall("201::1", true)
	s.SetPhones(map[string]bool{"201::1": true})
	if err := s.UseFolder(s.Snapshot().Dir); err == nil {
		t.Fatal("the folder chosen, the settings not kept")
	}
	if err := s.UseFolder(filepath.Join(write(t, t.TempDir(), "f", "x"), "d")); err == nil {
		t.Fatal("a folder in a file")
	}
	if p := &(Person{photoTag: "x"}); s.photoData(p) != nil {
		t.Fatal("a picture of no card")
	}
	if (&Snapshot{}).ByUID("") != nil {
		t.Fatal("a card of no UID")
	}
	if (&Snapshot{}).SameName(&Person{}) != nil {
		t.Fatal("same name as no name")
	}

	// settings unreadable, and not written as a folder is given
	cfgDir := t.TempDir()
	NewStore(cfgDir, filepath.Join(t.TempDir(), "d"), "laptop", 7777, nil)

	// the folder a file: not read, our card not made
	file := write(t, t.TempDir(), "f", "x")
	fs := NewStore(filepath.Join(t.TempDir(), "c.json"), file, "laptop", 7777, nil)
	fs.SetSelf("200::1")
	if fs.Snapshot().Me != nil {
		t.Fatal("our card made in a file")
	}

	// a folder not there yet: followed once a card makes it
	later := filepath.Join(t.TempDir(), "later")
	ls := NewStore(filepath.Join(t.TempDir(), "c.json"), later, "laptop", 7777, nil)
	ls.SetSelf("200::1")
	ls.Welcome()
	if ls.Snapshot().Me == nil || ls.unwatch == nil {
		t.Fatal("the folder made and followed")
	}
	ls.unwatch()

	// not followed: the watcher refused
	was := newWatcher
	newWatcher = func() (*fsnotify.Watcher, error) { return nil, errors.New("no watcher") }
	NewStore(filepath.Join(t.TempDir(), "c.json"), t.TempDir(), "laptop", 7777, nil)
	newWatcher = was
	if _, err := watchFolder(filepath.Join(t.TempDir(), "none"), func() {}); err == nil {
		t.Fatal("a folder not there followed")
	}

	// a read-only folder: cards not written, nor removed
	ro := testStore(t, map[string]string{"bob.vcf": strings.Replace(bobCard, "VERSION:3.0\n", "VERSION:3.0\nUID:BOB\n", 1)}, "200::1")
	me := ro.Snapshot().Me
	readOnly(t, ro.Snapshot().Dir)
	if me != nil {
		if err := ro.Remove(me.UID); err == nil {
			t.Fatal("Say's card removed from a read-only folder")
		}
	}
	if err := ro.Remove("BOB"); err == nil {
		t.Fatal("a card changed in a read-only folder")
	}
	if name, _ := ro.Received("201::1", []byte("BEGIN:VCARD\nFN:Bob\nNICKNAME:new\nitem1.URL:say:[201::1]\nEND:VCARD\n")); name == "" {
		t.Fatal("a known card's additions not written: not named")
	}
	if err := ro.TakeAsMe("BOB"); err == nil {
		t.Fatal("taken as ours in a read-only folder")
	}
}

// Ours taken by another card: this device taken off the one before, its
// other devices kept; a file that cannot be marked told.
func TestTakeAsMeEdges(t *testing.T) {
	s := testStore(t, map[string]string{"bob.vcf": strings.Replace(bobCard, "VERSION:3.0\n", "VERSION:3.0\nUID:BOB\n", 1)}, "200::1")
	me := s.Snapshot().Me
	if me == nil {
		t.Skip("no extended attributes")
	}
	if _, err := s.Update(me.UID, func(p *Person) { p.Devices = append(p.Devices, Device{Host: "200::5", Port: 7777}) }); err != nil {
		t.Fatal(err)
	}
	if err := s.TakeAsMe("BOB"); err != nil {
		t.Fatal(err)
	}
	if old := s.Snapshot().ByUID(me.UID); old.Has("200::1") || !old.Has("200::5") {
		t.Fatalf("the card before %+v", old.Devices)
	}

	// the card before cannot be written: told
	bobFile := filepath.Join(s.Snapshot().Dir, "bob.vcf")
	if err := os.Remove(bobFile); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bobFile, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	err := s.takeAsMeLocked(me.UID)
	s.mu.Unlock()
	if err == nil {
		t.Fatal("ours again, the card before not written: no error")
	}

	// no address of ours: the file only marked; read-only, not marked
	n := testStore(t, map[string]string{"ann.vcf": "BEGIN:VCARD\nUID:ANN\nFN:Ann\nEND:VCARD\n"}, "")
	path := filepath.Join(n.Snapshot().Dir, "ann.vcf")
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := n.TakeAsMe("ANN"); err == nil {
		t.Skip("a read-only file marked all the same")
	}

	// the system's book: kept in settings that cannot be written
	f := &fakeBook{status: Granted, grant: true, people: []osPerson{{ID: "A", Given: "Ann"}}}
	useBook(t, f)
	sys := NewStore(filepath.Join(t.TempDir(), "c.json"), "", "laptop", 7777, nil)
	if err := sys.UseSystem(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "read", func() bool { return sys.Snapshot().ByUID("A") != nil })
	sys.settings.path = filepath.Join(t.TempDir(), "no", "c.json")
	if err := sys.TakeAsMe("A"); err == nil {
		t.Fatal("ours kept in settings not written")
	}
	if err := sys.UseSystem(); err == nil {
		t.Fatal("the source kept in settings not written")
	}
}

func TestFixedFolder(t *testing.T) {
	dir := t.TempDir()
	FixFolder(dir)
	t.Cleanup(func() { FixFolder("") })
	s := NewStore(filepath.Join(t.TempDir(), "c.json"), t.TempDir(), "laptop", 7777, nil)
	if s.Snapshot().Dir != dir {
		t.Fatal("not the app's own folder")
	}
}

func TestPendingEdges(t *testing.T) {
	s := testStore(t, nil, "200::1")
	dir := s.pendingDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "note.txt", "x")
	write(t, dir, "201__1.vcf", "no card")
	if err := os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, "201__2.vcf")); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("ы", 80)
	write(t, dir, "201__3.vcf", "BEGIN:VCARD\nFN:"+long+"\nitem1.URL:say:[201::3]\nEND:VCARD\n")
	pd := s.loadPending()
	if len(pd) != 1 || len([]rune(pd[0].Name())) != 64 {
		t.Fatalf("pending %+v", pd)
	}
	// added to a card with no name at all: the name taken
	uid, err := s.Update("", func(p *Person) { p.Devices = []Device{{Host: "201::4", Port: 7777}} })
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Confirm(&Pending{Person: &Person{Given: "Gil", Family: "Ray"}, file: filepath.Join(dir, "none")}, uid); err != nil {
		t.Fatal(err)
	}
	if p := s.Snapshot().ByUID(uid); p.Given != "Gil" {
		t.Fatalf("named %+v", p)
	}
}
