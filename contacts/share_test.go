package contacts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testStore(t *testing.T, cards map[string]string, self string) *Store {
	t.Helper()
	dir := t.TempDir()
	for name, c := range cards {
		write(t, dir, name, c)
	}
	s := NewStore(filepath.Join(t.TempDir(), "c-contacts.json"), dir, "laptop", 7777, nil)
	s.SetSelf(self)
	s.Welcome() // the first start's steps done: our card made as before them
	return s
}

// Our card as sent: the names, the nickname, the devices with their labels;
// nothing else of the card (the photo, the phone).
func TestMyCardSent(t *testing.T) {
	s := testStore(t, map[string]string{"me.vcf": "BEGIN:VCARD\nVERSION:3.0\nUID:ME\nN:Ivanova;Alice;;;\nFN:Alice Ivanova\nNICKNAME:al\nTEL:+7 900\nPHOTO;ENCODING=b:AAAA\n" +
		"item1.URL:say:[200::1]\nitem1.X-ABLabel:laptop\nitem2.URL:say:[200::2]:7001\nitem2.X-ABLabel:phone\nEND:VCARD\n"}, "200::1")
	if s.Snapshot().Me == nil {
		t.Skip("no extended attributes: no card of ours in a folder")
	}
	data := string(s.MyCard())
	for _, want := range []string{"FN:Alice Ivanova", "NICKNAME:al", "say://[200::1]", "X-ABLabel:phone", "say://[200::2]:7001"} {
		if !strings.Contains(data, want) {
			t.Errorf("no %q in\n%s", want, data)
		}
	}
	for _, not := range []string{"TEL", "PHOTO", "UID"} {
		if strings.Contains(data, not) {
			t.Errorf("%s sent:\n%s", not, data)
		}
	}
}

// Our card given away (Share): as sent in a call, and the picture; still
// nothing else of the card (the phone, the email, the UID).
func TestShareCard(t *testing.T) {
	s := testStore(t, map[string]string{"me.vcf": "BEGIN:VCARD\nVERSION:3.0\nUID:ME\nN:Ivanova;Alice;;;\nFN:Alice Ivanova\nNICKNAME:al\nTEL:+7 900\nEMAIL:a@b.c\nNOTE:secret\nPHOTO;ENCODING=b;TYPE=JPEG:AAAA\n" +
		"item1.URL:say:[200::1]\nitem1.X-ABLabel:laptop\nitem2.URL:https://example.com\nEND:VCARD\n"}, "200::1")
	if s.Snapshot().Me == nil {
		t.Skip("no extended attributes: no card of ours in a folder")
	}
	data := string(s.ShareCard())
	for _, want := range []string{"FN:Alice Ivanova", "NICKNAME:al", "say://[200::1]", "X-ABLabel:laptop", "PHOTO;ENCODING=b;TYPE=JPEG:AAAA", "NOTE:secret"} {
		if !strings.Contains(data, want) {
			t.Errorf("no %q in\n%s", want, data)
		}
	}
	// What we tell of ourselves (NOTE) and the picture: given away where
	// everyone sees them.
	s.SetPrivacy(PrivAbout, Rule{Mode: ModeContacts})
	s.SetPrivacy(PrivPhoto, Rule{Mode: ModeNobody})
	if d := string(s.ShareCard()); strings.Contains(d, "NOTE") || strings.Contains(d, "PHOTO") {
		t.Errorf("not everyone's given away:\n%s", d)
	}
	for _, not := range []string{"TEL", "EMAIL", "UID", "example.com"} {
		if strings.Contains(data, not) {
			t.Errorf("%s given away:\n%s", not, data)
		}
	}
}

const bobCard = "BEGIN:VCARD\nVERSION:3.0\nN:Smith;Bob;;;\nFN:Bob Smith\nNICKNAME:bobby\n" +
	"item1.URL:say:[201::1]\nitem1.X-ABLabel:home\nitem2.URL:say:[201::2]\nitem2.X-ABLabel:phone\nEND:VCARD\n"

// A card from an address in the book: that person's; what it adds (a second
// device, the nickname) is written, nothing written over.
func TestReceivedKnown(t *testing.T) {
	s := testStore(t, map[string]string{"bob.vcf": "BEGIN:VCARD\nVERSION:3.0\nUID:B\nFN:Бобик\nitem1.URL:say:[201::1]\nitem1.X-ABLabel:дом\nEND:VCARD\n"}, "200::1")
	name, label := s.Received("201::1", []byte(bobCard))
	if name != "Бобик" || label != "дом" {
		t.Fatalf("shown as %q, %q", name, label)
	}
	p := s.Snapshot().ByUID("B")
	if p.Name() != "Бобик" || p.Nick != "bobby" || len(p.Devices) != 2 || p.Devices[0].Label != "дом" || p.Devices[1].Host != "201::2" {
		t.Fatalf("Bob after: %q %q %+v", p.Name(), p.Nick, p.Devices)
	}
	if len(s.Snapshot().Pending) != 0 {
		t.Fatal("a known address's card pending")
	}
}

// A device at a new address with a label the card has already is written
// numbered: "home 2", then "home 3"; the call shows it numbered.
func TestReceivedSameLabel(t *testing.T) {
	s := testStore(t, map[string]string{"bob.vcf": "BEGIN:VCARD\nVERSION:3.0\nUID:B\nFN:Bob\nitem1.URL:say:[201::1]\nitem1.X-ABLabel:home\nEND:VCARD\n"}, "200::1")
	card := func(host string) []byte {
		return []byte("BEGIN:VCARD\nVERSION:3.0\nFN:Bob\nitem1.URL:say:[201::1]\nitem1.X-ABLabel:home\nitem2.URL:say:[" + host + "]\nitem2.X-ABLabel:Home\nEND:VCARD\n")
	}
	s.Received("201::1", card("201::7"))
	if _, label := s.Received("201::7", card("201::8")); label != "Home 2" {
		t.Fatalf("shown as %q", label)
	}
	p := s.Snapshot().ByUID("B")
	var got []string
	for _, d := range p.Devices {
		got = append(got, d.Host+" "+d.Label)
	}
	if strings.Join(got, ", ") != "201::1 home, 201::7 Home 2, 201::8 Home 3" {
		t.Fatalf("Bob's devices: %v", got)
	}
}

// A card from an address not in the book waits, pending; confirmed it is a
// new card (or added to the one of that name); deleted it is gone.
func TestReceivedPending(t *testing.T) {
	s := testStore(t, map[string]string{"bob2.vcf": "BEGIN:VCARD\nVERSION:3.0\nUID:B2\nN:Smith;Bob;;;\nFN:Bob Smith\nitem1.URL:say:[209::9]\nEND:VCARD\n"}, "200::1")
	s.Received("201::1", []byte(bobCard))
	sn := s.Snapshot()
	if len(sn.Pending) != 1 || sn.Pending[0].From != "201::1" || len(sn.People) != 1 {
		t.Fatalf("pending %d, people %d", len(sn.Pending), len(sn.People))
	}
	same := sn.SameName(sn.Pending[0].Person)
	if len(same) != 1 || same[0].UID != "B2" {
		t.Fatalf("the same name: %+v", same)
	}
	if err := s.Confirm(sn.Pending[0], "B2"); err != nil {
		t.Fatal(err)
	}
	sn = s.Snapshot()
	if p := sn.ByUID("B2"); len(sn.Pending) != 0 || len(p.Devices) != 3 || p.Nick != "bobby" {
		t.Fatalf("added to Bob: %+v, pending %d", p, len(sn.Pending))
	}
	s.Received("203::3", []byte("BEGIN:VCARD\nVERSION:3.0\nFN:Eve\nitem1.URL:say:[203::3]\nEND:VCARD\n"))
	s.Reject(s.Snapshot().Pending[0])
	if len(s.Snapshot().Pending) != 0 {
		t.Fatal("deleted, still pending")
	}
	s.Received("204::4", []byte("BEGIN:VCARD\nVERSION:3.0\nN:;Carol;;;\nFN:Carol\nitem1.URL:say:[204::4]\nEND:VCARD\n"))
	if err := s.Confirm(s.Snapshot().Pending[0], ""); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Snapshot().byHost("204::4"); p == nil || p.Name() != "Carol" {
		t.Fatalf("Carol confirmed: %+v", p)
	}
}

// A received card without the device it came from is not kept; names come
// plain (no terminal sequences).
func TestReceivedChecked(t *testing.T) {
	s := testStore(t, nil, "200::1")
	s.Received("205::5", []byte("BEGIN:VCARD\nVERSION:3.0\nFN:Mallory\nitem1.URL:say:[201::1]\nEND:VCARD\n"))
	if len(s.Snapshot().Pending) != 0 {
		t.Fatal("a card without its own device kept")
	}
	name, _ := s.Received("206::6", []byte("BEGIN:VCARD\nVERSION:3.0\nFN:Ev\x1b[2Je\nitem1.URL:say:[206::6]\nEND:VCARD\n"))
	if name != "Ev[2Je" || len(s.Snapshot().Pending) != 1 {
		t.Fatalf("shown as %q, pending %d", name, len(s.Snapshot().Pending))
	}
}

// With no card of our own, the card sent is this device alone, named as
// the computer: never nothing.
func TestMyCardWithoutOne(t *testing.T) {
	s := NewStore(filepath.Join(t.TempDir(), "s.json"), t.TempDir(), "laptop", 7001, nil)
	s.SetSelf("200::9")
	p, err := parseShared(s.MyCard())
	if err != nil || p.Nick != hostName() || len(p.Devices) != 1 || p.Devices[0].Host != "200::9" || p.Devices[0].Label != "laptop" {
		t.Fatalf("the card sent: %+v (%v)", p, err)
	}
}

// A folder without a card of ours: none made before the first start's
// steps (they choose it); after them, one is: the computer's name, this
// device on it, marked ours.
func TestMyCardMadeAtStart(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(t.TempDir(), "s.json")
	s := NewStore(conf, dir, "laptop", 7001, nil)
	s.SetSelf("200::9")
	if sn := s.Snapshot(); sn.Me != nil || sn.Welcomed {
		t.Fatalf("before the steps: ours %+v, welcomed %v", sn.Me, sn.Welcomed)
	}
	if err := s.Welcome(); err != nil {
		t.Fatal(err)
	}
	me := s.Snapshot().Me
	if me == nil || me.Nick != hostName() || !me.Has("200::9") || !s.Snapshot().Welcomed {
		t.Fatalf("our card: %+v", me)
	}
	s2 := NewStore(conf, dir, "laptop", 7001, nil) // a second start: kept, not made again
	s2.SetSelf("200::9")
	if n := len(s2.Snapshot().All); n != 1 || s2.Snapshot().Me == nil {
		t.Fatalf("after a second start: %d cards, ours %v", n, s2.Snapshot().Me)
	}
}

// The same name however the card holds it: the parts, FN alone, all of it
// in the first name, another order, another case, ё; a middle name on one
// side only is the same person, two different middle names two.
func TestSameNameWords(t *testing.T) {
	sn := &Snapshot{All: []*Person{
		{UID: "parts", Given: "Евгений", Family: "Денисюк"},
		{UID: "given", Given: "евгений денисюк"},
		{UID: "middle", Given: "Евгений", Middle: "Петрович", Family: "Денисюк"},
		{UID: "other", Given: "Евгений", Family: "Петров"},
		{UID: "alone", Given: "Евгений"},
	}}
	uids := func(p *Person) string {
		var out []string
		for _, q := range sn.SameName(p) {
			out = append(out, q.UID)
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		p    *Person
		want string
	}{
		{&Person{Given: "Евгений", Family: "Денисюк"}, "parts given middle"},
		{&Person{fn: "Евгений Денисюк"}, "parts given middle"},
		{&Person{Given: "Денисюк", Family: "Евгений"}, "parts given middle"},
		{&Person{fn: "ЕВГЕНИЙ ДЕНИСЮК"}, "parts given middle"},
		{&Person{Given: "Евгений", Middle: "Иванович", Family: "Денисюк"}, "parts given"},
		{&Person{Given: "Евгений"}, "alone"},
		{&Person{Given: "Пётр", Family: "Денисюк"}, ""},
		{&Person{}, ""},
	} {
		if got := uids(c.p); got != c.want {
			t.Errorf("%+v: %q, want %q", c.p, got, c.want)
		}
	}
	ye := &Snapshot{All: []*Person{{UID: "e", Given: "Петр", Family: "Семенов"}}}
	if len(ye.SameName(&Person{fn: "Пётр Семёнов"})) != 1 {
		t.Error("ё is е")
	}
}

// Say run before with a card of ours (a settings file there): the first
// start's steps are taken as done; a first start with a card of ours
// already in the folder is not.
func TestWelcomedBefore(t *testing.T) {
	dir := t.TempDir()
	fresh := NewStore(filepath.Join(t.TempDir(), "s.json"), dir, "laptop", 7001, nil)
	fresh.SetSelf("200::9")
	if _, err := fresh.CreateMe("", func(p *Person) { p.Given = "Me" }); err != nil {
		t.Fatal(err)
	}
	if sn := fresh.Snapshot(); sn.Me == nil || sn.Welcomed {
		t.Fatalf("a first start: ours %v, welcomed %v", sn.Me, sn.Welcomed)
	}
	conf := filepath.Join(t.TempDir(), "s.json")
	os.WriteFile(conf, []byte("{}"), 0o600)
	old := NewStore(conf, dir, "laptop", 7001, nil)
	old.SetSelf("200::9")
	if sn := old.Snapshot(); sn.Me == nil || !sn.Welcomed {
		t.Fatalf("run before: ours %v, welcomed %v", sn.Me, sn.Welcomed)
	}
	if st, _ := LoadSettings(conf); !st.Welcomed {
		t.Fatal("not kept")
	}
}

// Our picture in a call: to anyone by default; to the people in the book
// only, once so chosen; without it where the card would not fit a frame.
func TestMyCardForPhoto(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "bob.vcf"), []byte("BEGIN:VCARD\nVERSION:3.0\nUID:BOB\nFN:Bob\nitem1.URL:say:[201::1]\nEND:VCARD\n"), 0o644)
	s := NewStore(filepath.Join(t.TempDir(), "s.json"), dir, "laptop", 7001, nil)
	s.SetSelf("200::9")
	uid, err := s.CreateMe("", func(p *Person) { p.Given = "Me"; p.SetPhoto([]byte{1, 2, 3}) })
	if err != nil || uid == "" {
		t.Fatal(err)
	}
	has := func(host string) bool { return strings.Contains(string(s.MyCardFor(host)), "PHOTO") }
	if !has("201::1") || !has("209::9") {
		t.Fatal("anyone: no picture")
	}
	if err := s.SetPrivacy(PrivPhoto, Rule{Mode: ModeContacts}); err != nil || s.Snapshot().Privacy[PrivPhoto].Mode != ModeContacts {
		t.Fatal(err)
	}
	if !has("201::1") || has("209::9") || has("200::9") {
		t.Fatal("the book's people only: wrong")
	}
	s.SetPrivacy(PrivPhoto, Rule{})
	s.mu.Lock()
	s.updateLocked(uid, func(p *Person) { p.SetPhoto(make([]byte, CallCard)) })
	s.readLocked()
	s.mu.Unlock()
	if has("201::1") || len(s.MyCardFor("201::1")) == 0 {
		t.Fatal("a card too big for a call sent with its picture")
	}
}

// Each section's mode and the people apart from it: everyone but those
// never; our contacts and those always, but those never; no one but those
// always. A card given away shows what everyone sees; a call's card what
// its peer may.
func TestPrivacy(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "bob.vcf"), []byte("BEGIN:VCARD\nVERSION:3.0\nUID:BOB\nFN:Bob\nitem1.URL:say:[201::1]\nEND:VCARD\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "ann.vcf"), []byte("BEGIN:VCARD\nVERSION:3.0\nUID:ANN\nFN:Ann\nitem1.URL:say:[202::1]\nEND:VCARD\n"), 0o644)
	conf := filepath.Join(t.TempDir(), "s.json")
	s := NewStore(conf, dir, "laptop", 7001, nil)
	s.SetSelf("200::9")
	if _, err := s.CreateMe("", func(p *Person) { p.Given = "Me"; p.About = "hi\nthere"; p.Birthday = "--05-17" }); err != nil {
		t.Fatal(err)
	}
	eve := "209::9"
	for _, c := range []struct {
		rule           Rule
		bob, ann, eve_ bool
	}{
		{Rule{}, true, true, true},
		{Rule{Never: []string{"BOB", Addressed(eve)}}, false, true, false},
		{Rule{Mode: ModeContacts}, true, true, false},
		{Rule{Mode: ModeContacts, Never: []string{"ANN"}, Always: []string{Addressed(eve)}}, true, false, true},
		{Rule{Mode: ModeNobody}, false, false, false},
		{Rule{Mode: ModeNobody, Always: []string{"BOB"}, Never: []string{"ANN"}}, true, false, false},
	} {
		if err := s.SetPrivacy(PrivCalls, c.rule); err != nil {
			t.Fatal(err)
		}
		if s.Allows(PrivCalls, "201::1") != c.bob || s.Allows(PrivCalls, "[202::1]") != c.ann || s.Allows(PrivCalls, eve) != c.eve_ {
			t.Fatalf("%+v: bob %v ann %v eve %v", c.rule, s.Allows(PrivCalls, "201::1"), s.Allows(PrivCalls, "202::1"), s.Allows(PrivCalls, eve))
		}
	}
	if s.Allows(PrivCalls, "200::9") {
		t.Fatal("our own device counted as a contact with no one")
	}
	// One person in one list: never wins.
	s.SetPrivacy(PrivPhoto, Rule{Mode: ModeContacts, Never: []string{"BOB"}, Always: []string{"BOB"}})
	if r := s.Privacy(PrivPhoto); len(r.Always) != 0 || len(r.Never) != 1 {
		t.Fatalf("both lists: %+v", r)
	}
	// The cards sent: what each may see.
	s.SetPrivacy(PrivAbout, Rule{Mode: ModeContacts})
	s.SetPrivacy(PrivBirthday, Rule{Mode: ModeNobody, Always: []string{"ANN"}})
	card := func(host string) string { return string(s.MyCardFor(host)) }
	if c := card("201::1"); !strings.Contains(c, `NOTE:hi\nthere`) || strings.Contains(c, "BDAY") {
		t.Fatalf("bob's: %q", c)
	}
	if c := card("202::1"); !strings.Contains(c, "NOTE:") || !strings.Contains(c, "BDAY;X-APPLE-OMIT-YEAR=1604:1604-05-17") {
		t.Fatalf("ann's: %q", c)
	}
	if c := card(eve); strings.Contains(c, "NOTE") || strings.Contains(c, "BDAY") {
		t.Fatalf("eve's: %q", c)
	}
	if c := string(s.ShareCard()); strings.Contains(c, "NOTE") || strings.Contains(c, "BDAY") {
		t.Fatalf("given away: %q", c)
	}
	// Kept, and read again; the rule of before read into it.
	if st, _ := LoadSettings(conf); st.Privacy[PrivBirthday].Mode != ModeNobody {
		t.Fatalf("not kept: %+v", st.Privacy)
	}
	old := filepath.Join(t.TempDir(), "old.json")
	os.WriteFile(old, []byte(`{"photo_to":"contacts"}`), 0o600)
	if st, _ := LoadSettings(old); st.Privacy[PrivPhoto].Mode != ModeContacts || st.PhotoTo != "" {
		t.Fatalf("the photo's rule of before: %+v", st)
	}
}

// What one tells of oneself and one's birthday: on the card, read back;
// received, kept as sent; typed as people type a date.
func TestAboutBirthday(t *testing.T) {
	for in, want := range map[string]string{
		"17.05.1990": "1990-05-17", "17.05": "--05-17", "1.2.": "--02-01", "1990-05-17": "1990-05-17",
		"19900517": "1990-05-17", "--0517": "--05-17", "1604-05-17": "--05-17", "29.02": "--02-29", "": "",
	} {
		if got, err := ParseBirthday(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"31.02.2001", "29.02.2001", "13.13", "x", "1.2.3.4", "99999999"} {
		if _, err := ParseBirthday(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
	if BirthdayShown("--05-17") != "17.05" || BirthdayShown("1990-05-17") != "17.05.1990" || BirthdayShown("") != "" {
		t.Fatal("shown")
	}
	dir := t.TempDir()
	b := &Book{Dir: dir}
	p := &Person{Given: "Ann", About: "a;b,c", Birthday: "1990-05-17"}
	if err := b.Save(p); err != nil {
		t.Fatal(err)
	}
	q := &Person{Given: "Bob", Birthday: "--12-31"}
	b.Save(q)
	got, _ := Load(dir)
	if a := got.ByUID(p.UID); a == nil || a.About != "a;b,c" || a.Birthday != "1990-05-17" {
		t.Fatalf("read back: %+v", a)
	}
	if a := got.ByUID(q.UID); a == nil || a.Birthday != "--12-31" {
		t.Fatalf("no year: %+v", a)
	}
	long := strings.Repeat("ж", AboutMax+10)
	r, _ := parseShared([]byte("BEGIN:VCARD\nVERSION:3.0\nFN:X\nNOTE:" + long + "\\nline\x07\nBDAY:1990-05-17\nEND:VCARD\n"))
	if len([]rune(r.About)) != AboutMax || r.Birthday != "1990-05-17" {
		t.Fatalf("received: %d runes, %q", len([]rune(r.About)), r.Birthday)
	}
}
