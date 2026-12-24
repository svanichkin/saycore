package contacts

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// A call's two sides send each other their own cards (only what a contact
// needs: the names, the nickname, the devices with their labels). A card
// from an address already in the book is that person's, for sure (an
// address of the mesh comes from its key): what it adds is written to
// their card, nothing written over. A card from an address the book does
// not have waits among the pending ones, Say's own (not the book), until
// it is confirmed: anyone may say they are anyone.

// Pending is a card received in a call from an address not in the book.
type Pending struct {
	*Person
	From string // the address it came from (the device that called)
	file string
}

// MyCard is our own card as sent in a call. Without one, a card of this
// device alone, its nickname the computer's name: the peer has something
// to confirm all the same.
func (s *Store) MyCard() []byte { return s.myCard(shown{}) }

// CallCard is the most a card sent in a call may be (tcp's frame).
const CallCard = 32 << 10

// MyCardFor is our card as sent in a call to host: our picture, what we
// tell of ourselves and our birthday on it where the privacy's sections
// let host see them (the picture where the card still fits a call's frame).
func (s *Store) MyCardFor(host string) []byte {
	s.mu.Lock()
	what := shown{photo: s.allowsLocked(PrivPhoto, host), about: s.allowsLocked(PrivAbout, host),
		birthday: s.allowsLocked(PrivBirthday, host)}
	s.mu.Unlock()
	if c := s.myCard(what); len(c) <= CallCard || !what.photo {
		return c
	}
	what.photo = false
	return s.myCard(what)
}

// shown is what of ours goes on our card, beside the names and addresses.
type shown struct{ photo, about, birthday bool }

// toAnyone is what goes to anyone (a card given away): what the privacy's
// sections show to everyone.
func (s *Store) toAnyone() shown {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := func(section string) bool { return s.settings.Privacy[section].Mode == ModeAll }
	return shown{photo: all(PrivPhoto), about: all(PrivAbout), birthday: all(PrivBirthday)}
}

// meUID is our card's UID ("": none).
func (sn *Snapshot) meUID() string {
	if sn.Me == nil {
		return ""
	}
	return sn.Me.UID
}

// Welcome marks the first start's steps done: Say's menu opens; with no
// card of ours in a folder, one is made as before them.
func (s *Store) Welcome() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings.Welcomed = true
	err := s.settings.Save()
	s.ensureLocked()
	s.publishLocked()
	return err
}

// ShareCard is our own card as given away (Share: AirDrop, Messages): the
// names, the nickname, the Say addresses, and the picture, what we tell of
// ourselves and our birthday where they are shown to everyone; nothing
// else of the book's card (no phones, no emails).
func (s *Store) ShareCard() []byte { return s.myCard(s.toAnyone()) }

// myCard is our card with only what a contact needs, and what of ours
// what says.
func (s *Store) myCard(what shown) []byte {
	me := s.Snapshot().Me
	if me == nil {
		me = &Person{Nick: hostName()}
	}
	c := &card{}
	c.set("VERSION", "3.0")
	p := &Person{Given: me.Given, Family: me.Family, Middle: me.Middle, Nick: me.Nick, fn: me.Name(), c: c,
		Devices: append([]Device(nil), me.Devices...)}
	// The card sent always has this device, the one calling: the peer keeps
	// a card from an unknown address only with that address on it (a card
	// in the system's book, or one that did not keep it, may lack it).
	s.mu.Lock()
	s.putHere(p)
	s.mu.Unlock()
	if what.about {
		p.About = me.About
	}
	if what.birthday {
		p.Birthday = me.Birthday
	}
	writeNames(c, p)
	writeAbout(c, p)
	writeDevices(c, p)
	if what.photo {
		if data := s.photoData(me); len(data) > 0 {
			writePhoto(c, data)
		}
	}
	var b strings.Builder
	c.write(&b)
	return []byte(b.String())
}

// hostname is the system's (a test's own).
var hostname = os.Hostname

// hostName is the computer's name, its local domain off ("Say" without one).
func hostName() string {
	h, err := hostname()
	if err != nil || h == "" {
		return "Say"
	}
	for _, d := range []string{".local", ".lan", ".home"} {
		h = strings.TrimSuffix(h, d)
	}
	return h
}

// maxPending is how many received cards wait at most: calls from many
// addresses do not fill the disk.
const maxPending = 50

// parseShared reads a card received in a call: its names and labels made
// plain text (no control characters: a terminal draws them; not too long).
func parseShared(data []byte) (*Person, error) {
	cards := parseCards(data)
	if len(cards) == 0 {
		return nil, errors.New("no card")
	}
	p := personOf(cards[0], "")
	if data := cards[0].photoData(); len(data) > 0 { // the picture, made a card's (a square JPEG): a card given in a file has it
		if jpeg := SquarePhoto(data); jpeg != nil {
			p.newPhoto = &jpeg
		}
	}
	p.c, p.UID, p.ghost, p.face = nil, "", nil, nil // Say's own links are for one's own cards
	p.Given, p.Family, p.Middle, p.Nick, p.fn = plain(p.Given), plain(p.Family), plain(p.Middle), plain(p.Nick), plain(p.fn)
	p.About = plainText(p.About)
	for i := range p.Devices {
		p.Devices[i].Label = plain(p.Devices[i].Label)
	}
	return p, nil
}

// AboutMax is the most runes of what one tells of oneself (About).
const AboutMax = 500

// plainText is a received text of some lines (About): no control
// characters but the lines' ends, at most AboutMax runes.
func plainText(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r", ""), "\n")
	for i, l := range lines {
		lines[i] = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, l)
	}
	r := []rune(strings.TrimSpace(strings.Join(lines, "\n")))
	if len(r) > AboutMax {
		r = r[:AboutMax]
	}
	return string(r)
}

// plain is a received text without control characters, at most 64 runes.
func plain(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			continue
		}
		if n++; n > 64 {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// Received takes the card a call's peer sent from the address from, and
// returns its name as the list shows it (and the calling device's label:
// as the book has it for a known address, else as sent) for the screen.
func (s *Store) Received(from string, data []byte) (name, label string) {
	p, err := parseShared(data)
	if err != nil || (p.Name() == "" && len(p.Devices) == 0) {
		return "", ""
	}
	from = strings.Trim(from, "[]")
	sent := false // the card has the device it came from
	for _, d := range p.Devices {
		if sameHost(d.Host, from) {
			label, sent = d.Label, true
		}
	}
	s.mu.Lock()
	known, _ := s.book.ByHost(from)
	display := s.settings.Display
	if known != nil {
		// Theirs for sure: what they add is written, nothing over.
		if _, err := s.updateLocked(known.UID, func(q *Person) { s.mergeLocked(q, p) }); err != nil {
			log.Printf("[contacts] a known card's additions: %v", err)
		}
		s.readLocked()
		if q, _ := s.book.ByHost(from); q != nil {
			known = q
			for _, d := range q.Devices { // shown as written here (maybe numbered)
				if sameHost(d.Host, from) && d.Label != "" {
					label = d.Label
				}
			}
		}
		s.mu.Unlock()
		log.Printf("[contacts] card from %s: %s's, what it adds written", from, known.Display(display))
		return known.Display(display), label
	}
	full := len(s.pending) >= maxPending
	s.mu.Unlock()
	name = p.Display(display)
	switch {
	case !sent:
		log.Printf("[contacts] card from %s (%s) not kept: it has no device at that address", from, name)
		return name, label
	case full:
		log.Printf("[contacts] card from %s (%s) not kept: %d cards wait already", from, name, maxPending)
		return name, label
	}
	if err := s.savePending(from, data); err != nil {
		log.Printf("[contacts] a received card not kept: %v", err)
		return name, label
	}
	log.Printf("[contacts] card from %s (%s): waits to be confirmed", from, name)
	s.mu.Lock()
	s.pending = s.loadPending()
	s.publishLocked()
	s.mu.Unlock()
	return name, label
}

// ReceivedFile takes a card given in a file (a .vcf opened in Say): only
// what a contact needs is kept (the names, the nickname, the picture, the
// Say addresses), and it waits among the pending ones, under its first Say
// address, until it is confirmed: a file is anyone's word. It returns that
// address; a card without one is not kept.
func (s *Store) ReceivedFile(data []byte) (from string, err error) {
	p, err := parseShared(data)
	if err != nil {
		return "", err
	}
	if len(p.Devices) == 0 {
		return "", errors.New("the card has no Say address")
	}
	from = strings.Trim(p.Devices[0].Host, "[]")
	c := &card{}
	c.set("VERSION", "3.0")
	p.c = c
	writeNames(c, p)
	writeDevices(c, p)
	if p.newPhoto != nil {
		writePhoto(c, *p.newPhoto)
	}
	var b strings.Builder
	c.write(&b)
	s.mu.Lock()
	full := len(s.pending) >= maxPending
	s.mu.Unlock()
	if full {
		return "", fmt.Errorf("%d cards wait already", maxPending)
	}
	if err := s.savePending(from, []byte(b.String())); err != nil {
		return "", err
	}
	log.Printf("[contacts] card given in a file (%s, %s): waits to be confirmed", p.Name(), from)
	s.mu.Lock()
	s.pending = s.loadPending()
	s.publishLocked()
	s.mu.Unlock()
	return from, nil
}

// mergeLocked adds to q what p has and q lacks: the name where q has none
// at all, the nickname, labels of devices q has without, devices at
// addresses no card in the book has (a label q has already numbered:
// "laptop 2").
func (s *Store) mergeLocked(q, p *Person) {
	if q.Name() == "" { // no name at all (a card with only FN has one)
		q.Given, q.Family, q.Middle = p.Given, p.Family, p.Middle
	}
	if q.Nick == "" {
		q.Nick = p.Nick
	}
	// What they tell of themselves and their birthday are theirs: as
	// they send them now (not sent: kept, they may not show them to us).
	if p.About != "" {
		q.About = p.About
	}
	if p.Birthday != "" {
		q.Birthday = p.Birthday
	}
	for _, d := range p.Devices {
		if q.Has(d.Host) {
			for i := range q.Devices {
				if q.Devices[i].Host == d.Host && q.Devices[i].Label == "" {
					q.Devices[i].Label = freeLabel(q.Devices, d.Label)
				}
			}
			continue
		}
		if other, _ := s.book.ByHost(d.Host); other != nil {
			continue // someone else's in the book: not taken
		}
		d.Label = freeLabel(q.Devices, d.Label)
		q.Devices = append(q.Devices, d)
	}
}

// freeLabel is label, or, when one of ds has it already (case aside), the
// label with the first number none has: "laptop 2", "laptop 3".
func freeLabel(ds []Device, label string) string {
	taken := func(l string) bool {
		for _, d := range ds {
			if strings.EqualFold(d.Label, l) {
				return true
			}
		}
		return false
	}
	if label == "" || !taken(label) {
		return label
	}
	for n := 2; ; n++ {
		if l := label + " " + strconv.Itoa(n); !taken(l) {
			return l
		}
	}
}

func sameHost(a, b string) bool {
	if a == b {
		return true
	}
	ia, ib := net.ParseIP(a), net.ParseIP(b)
	return ia != nil && ib != nil && ia.Equal(ib)
}

// pendingDir is where pending cards wait: beside the settings, Say's own.
func (s *Store) pendingDir() string {
	return strings.TrimSuffix(s.settings.path, filepath.Ext(s.settings.path)) + "-pending"
}

// savePending keeps a pending card, one per address (the latest). The file
// is named by the address, ":" as "_": an address is always an IP address
// (the connection's, or ParseAddr's), so nothing else gets into the name.
func (s *Store) savePending(from string, data []byte) error {
	dir := s.pendingDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if net.ParseIP(from) == nil {
		return errors.New("not an address")
	}
	name := strings.ReplaceAll(from, ":", "_") + ".vcf"
	return os.WriteFile(filepath.Join(dir, name), data, 0o600)
}

// loadPending reads the pending cards (on start and when they change: the
// snapshots share the list).
func (s *Store) loadPending() []*Pending {
	entries, _ := os.ReadDir(s.pendingDir())
	var out []*Pending
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".vcf") {
			continue
		}
		path := filepath.Join(s.pendingDir(), e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		p, err := parseShared(data)
		if err != nil {
			continue
		}
		from := strings.ReplaceAll(strings.TrimSuffix(e.Name(), ".vcf"), "_", ":")
		out = append(out, &Pending{Person: p, From: from, file: path})
	}
	return out
}

// Confirm takes a pending card into the book: as a new card (into "") or
// added to the card into (what it adds; nothing written over).
func (s *Store) Confirm(pd *Pending, into string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := pd.Person
	_, err := s.updateLocked(into, func(q *Person) {
		if into == "" {
			q.Given, q.Family, q.Middle, q.Nick = p.Given, p.Family, p.Middle, p.Nick
			if q.Given == "" && q.Family == "" && p.Name() != "" {
				q.Given = p.Name()
			}
		}
		s.mergeLocked(q, p)
		if p.newPhoto != nil && q.photoTag == "" && q.newPhoto == nil { // its picture, where there is none (nothing written over)
			q.SetPhoto(*p.newPhoto)
		}
	})
	if err == nil {
		_ = os.Remove(pd.file)
		s.pending = s.loadPending()
	}
	s.readLocked()
	return err
}

// Reject drops a pending card.
func (s *Store) Reject(pd *Pending) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = os.Remove(pd.file)
	s.pending = s.loadPending()
	s.publishLocked()
}

// SameName are the cards in the book with the pending card's name: where
// it may be added. Names are words, in any order, any case, ё as е, from
// the name's parts or, without them, the whole name (a card with FN alone,
// or all of it in the first name's field); one side may have one word more
// (a middle name), two different are two people.
func (sn *Snapshot) SameName(p *Person) []*Person {
	want := nameWords(p)
	if len(want) == 0 {
		return nil
	}
	var out []*Person
	for _, q := range sn.All {
		if sameWords(want, nameWords(q)) {
			out = append(out, q)
		}
	}
	return out
}

// nameWords are a person's name's words, lower case, ё as е, sorted.
func nameWords(p *Person) []string {
	name := joinName(p.Given, p.Middle, p.Family)
	if name == "" {
		name = p.Name()
	}
	w := strings.Fields(strings.ReplaceAll(strings.ToLower(name), "ё", "е"))
	sort.Strings(w)
	return w
}

// sameWords: the same words, or the longer one word more, both of two
// words at least (a middle name on one side only).
func sameWords(a, b []string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	switch {
	case len(a) == len(b):
		return slices.Equal(a, b)
	case len(b) != len(a)+1 || len(a) < 2:
		return false
	}
	extra := 0
	for i, j := 0, 0; j < len(b); j++ {
		if i < len(a) && a[i] == b[j] {
			i++
		} else if extra++; extra > 1 {
			return false
		}
	}
	return true
}

// ReadCard reads a card given (a .vcf: the one chosen in the system's
// window of contacts) as a received one: only what a contact needs, its
// picture made a card's (NewPhoto).
func ReadCard(data []byte) (*Person, error) { return parseShared(data) }

// NewPhoto is the picture a card read (ReadCard) has to write (nil: none).
func (p *Person) NewPhoto() []byte {
	if p.newPhoto == nil {
		return nil
	}
	return *p.newPhoto
}
