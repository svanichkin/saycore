package contacts

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Ghost mode is on the card itself, under a link of its own, each address
// apart; kept as the card is written, gone with the address or turned off.
func TestGhostOnCard(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "alice.vcf", aliceCard)
	b, _ := Load(dir)
	a := b.ByUID("AAAA-1").Clone()
	a.Devices = []Device{{Host: "200::1", Port: DefaultPort}, {Host: "200::2", Port: DefaultPort}}
	a.SetGhost("200::9", true) // none of the card's
	a.SetGhost("200::1", true)
	a.SetGhost("200::2", true)
	save := func(p *Person) *Person {
		t.Helper()
		if err := b.Save(p); err != nil {
			t.Fatal(err)
		}
		b, _ = Load(dir)
		return b.ByUID("AAAA-1").Clone()
	}
	a = save(a)
	data, _ := os.ReadFile(filepath.Join(dir, "alice.vcf"))
	if !strings.Contains(string(data), "URL:say://ghost/200::1/200::2") || len(a.Devices) != 2 {
		t.Fatalf("written as %s", data)
	}
	a.Given = "Alisa"
	if a = save(a); !a.Ghost("200::1") || !a.Ghost("200::2") || a.Ghost("200::9") {
		t.Fatalf("read back as %v", a.ghost)
	}
	a.SetGhost("200::2", false)
	if a = save(a); !a.Ghost("200::1") || a.Ghost("200::2") {
		t.Fatalf("one turned off: %v", a.ghost)
	}
	a.Devices = a.Devices[1:]
	if a = save(a); len(a.ghost) != 0 {
		t.Fatalf("an address gone from the card: %v", a.ghost)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "alice.vcf"))
	if strings.Contains(string(data), "ghost") {
		t.Fatalf("left on the card: %s", data)
	}
}

// The file's mark of before is read, and moves on to the card as it is
// written: turned off then, it does not come back.
func TestGhostMarkMoved(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "alice.vcf", aliceCard)
	path := filepath.Join(dir, "alice.vcf")
	b, _ := Load(dir)
	host := b.ByUID("AAAA-1").Devices[0].Host
	if setAttr(path, ghostAttr, host+"\n200::9") != nil {
		t.Skip("no extended attributes here")
	}
	s := NewStore(filepath.Join(t.TempDir(), "c.json"), dir, "mac", DefaultPort, nil)
	if !s.Ghost(host) || s.Ghost("200::9") {
		t.Fatal("the mark not read")
	}
	if !s.SetGhost(host, false) || s.Ghost(host) {
		t.Fatal("not turned off")
	}
	if v, _ := getAttr(path, ghostAttr); v != "200::9" {
		t.Fatalf("the mark left: %q", v)
	}
	if s.SetGhost("200::9", true) {
		t.Fatal("kept for no card")
	}
}

// The system's book keeps both as links beside the addresses; our face goes
// with its picture, and neither is on a card sent or taken from one received.
func TestOwnLinks(t *testing.T) {
	f := &fakeBook{status: Granted, me: "ME", people: []osPerson{
		{ID: "A", Given: "Ann", URL: []osURL{{Label: "home", URL: "say://[201::1]"}}},
		{ID: "ME", Given: "Me", URL: []osURL{{URL: "say://[200::1]"}}},
	}}
	useBook(t, f)
	path := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(path, []byte(`{"source":"os"}`), 0o600)
	s := NewStore(path, "", "mac", DefaultPort, nil)
	s.SetSelf("200::1")
	eventually(t, "read", func() bool { return s.Snapshot().Me != nil })
	if !s.SetGhost("201::1", true) || !s.Ghost("201::1") {
		t.Fatal("not kept")
	}
	face := []byte{0, 1, 0xfb, 0xff, 7}
	if _, err := s.Update("ME", func(p *Person) { p.SetPhoto([]byte{1}); p.SetFace(face) }); err != nil {
		t.Fatal(err)
	}
	b, _ := LoadOS()
	if a := b.ByUID("A"); !a.Ghost("201::1") || len(a.Devices) != 1 {
		t.Fatalf("Ann %+v", a)
	}
	me := b.ByUID("ME")
	if !bytes.Equal(me.Face(), face) || len(me.Devices) != 1 {
		t.Fatalf("ours %+v", me)
	}
	if c := string(s.ShareCard()); strings.Contains(c, "face") || strings.Contains(c, "ghost") {
		t.Fatalf("sent: %s", c)
	}
	got, err := parseShared([]byte("BEGIN:VCARD\nFN:X\nURL:say://[201::5]\nURL:say://ghost/201::5\nURL:say://face/AAAA\nEND:VCARD\n"))
	if err != nil || len(got.links()) != 1 {
		t.Fatalf("taken from a card received: %+v %v", got, err)
	}
	q := me.Clone()
	if q.SetPhoto([]byte{2}); q.Face() != nil || me.Face() == nil {
		t.Fatal("another picture's face")
	}
	q = b.ByUID("A").Clone()
	if q.SetGhost("201::1", false); !slices.Equal(b.ByUID("A").ghost, []string{"201::1"}) {
		t.Fatal("the card read changed")
	}
}
