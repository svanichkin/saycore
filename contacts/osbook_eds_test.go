//go:build (linux && !android) || freebsd || netbsd

package contacts

import (
	"bytes"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Evolution's data server on a session's bus of the test's own (SAY_EDS=1,
// dbus-run-session, an empty home): our card and the others go there from
// the folder, are read, written, their pictures kept; a card another
// program writes is seen.
func TestEvolution(t *testing.T) {
	if os.Getenv("SAY_EDS") == "" {
		t.Skip("SAY_EDS: a session's bus to try it on")
	}
	if !OSBookAvailable() || OSBookStatus() != Granted {
		t.Fatal("no data server")
	}
	dir := t.TempDir()
	conf := filepath.Join(dir, "c.json")
	s := NewStore(conf, "", "laptop", 7777, nil)
	if s.Snapshot().Source != "" {
		t.Fatal("used without being chosen")
	}
	if err := s.UseFolder(filepath.Join(dir, "cards")); err != nil {
		t.Fatal(err)
	}
	s.SetSelf("201::9")
	jpeg := SquareOf(image.NewRGBA(image.Rect(0, 0, 64, 64)))
	if _, err := s.CreateMe("", func(p *Person) {
		p.Given, p.Family, p.About, p.Birthday = "Мария", "Ван; дер, Берг", "Привет,\nя тут", "1990-05-17"
		p.SetPhoto(jpeg)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update("", func(p *Person) {
		p.Given, p.Devices = "Ann", []Device{{Label: "home", Host: "201::1", Port: 7777}, {Label: "phone", Host: "201::2", Port: 7001}}
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ConnectSystem(); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := s.MoveFolder(); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	named := func(s *Store, given string) *Person {
		for _, p := range s.Snapshot().All {
			if p.Given == given {
				return p
			}
		}
		return nil
	}
	check := func(s *Store) {
		t.Helper()
		eventually(t, "both read", func() bool { return named(s, "Мария") != nil && named(s, "Ann") != nil && s.Snapshot().Me != nil })
		me := s.Snapshot().Me
		if me.Family != "Ван; дер, Берг" || me.About != "Привет,\nя тут" || me.Birthday != "1990-05-17" || !me.Has("201::9") {
			t.Fatalf("our card %+v", me)
		}
		if got := s.Photo(me.UID); !bytes.Equal(got, jpeg) {
			t.Fatalf("our picture: %d bytes of %d", len(got), len(jpeg))
		}
		if ann := named(s, "Ann"); len(ann.Devices) != 2 || ann.Devices[1] != (Device{Label: "phone", Host: "201::2", Port: 7001}) {
			t.Fatalf("Ann %+v", ann)
		}
	}
	check(s)
	// Another Say's store over the same book (its own connection): it sees
	// what the first writes, without being asked.
	was := sys
	defer func() { sys = was }()
	sys = systemBook()
	s2 := NewStore(conf, "", "laptop", 7777, nil)
	s2.SetSelf("201::9")
	check(s2)
	time.Sleep(time.Second) // followed by now
	ann := named(s, "Ann").UID
	if _, err := s.Update(ann, func(p *Person) { p.Nick, p.Devices = "Annie", p.Devices[:1] }); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the change seen", func() bool { a := named(s2, "Ann"); return a != nil && a.Nick == "Annie" && len(a.Devices) == 1 })
	// The picture taken off; the rest stays.
	if _, err := s.Update(s.Snapshot().Me.UID, func(p *Person) { p.SetPhoto(nil) }); err != nil {
		t.Fatal(err)
	}
	eventually(t, "no picture", func() bool { m := s2.Snapshot().Me; return m != nil && m.PhotoTag() == "" && m.About != "" })
	// Taken out of Say: the card stays, its addresses go.
	if err := s.Remove(ann); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Ann out", func() bool { return named(s2, "Ann") != nil && len(s2.Snapshot().People) == 0 })
}
