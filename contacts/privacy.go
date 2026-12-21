package contacts

import (
	"slices"
	"strings"
)

// Who may see or do what of ours, in four sections, each the same way
// (Telegram's): everyone, our contacts, or no one, and people apart from
// that: never (with everyone, with our contacts) and always (with our
// contacts, with no one). Our contacts are the people with that address on
// a card in the book; the people apart are cards of the book (their UID)
// or addresses (Addressed: someone who called, not in the book).

// The sections (Settings.Privacy).
const (
	PrivPhoto    = "photo"    // our picture on our card
	PrivAbout    = "about"    // what we tell of ourselves (About)
	PrivBirthday = "birthday" // our birthday
	PrivCalls    = "calls"    // who may call us
)

// PrivSections are the sections in the order they are shown.
var PrivSections = []string{PrivPhoto, PrivAbout, PrivBirthday, PrivCalls}

// The modes (Rule.Mode).
const (
	ModeAll      = ""
	ModeContacts = "contacts"
	ModeNobody   = "nobody"
)

// Rule is a section's: its mode, and the people apart from it (a card's
// UID, or Addressed for an address). Never counts with everyone and with
// our contacts, Always with our contacts and with no one; one person is in
// one of them at most.
type Rule struct {
	Mode   string   `json:"mode,omitempty"`
	Never  []string `json:"never,omitempty"`
	Always []string `json:"always,omitempty"`
}

// Addressed is how an address stands among the people apart (one not in
// the book: from the calls' history).
func Addressed(host string) string { return "addr:" + strings.Trim(host, "[]") }

// AddressOf is the address of one apart by it ("" a card's UID).
func AddressOf(who string) string {
	if h, ok := strings.CutPrefix(who, "addr:"); ok {
		return h
	}
	return ""
}

// HasNever, HasAlways: the lists count in the mode.
func (r Rule) HasNever() bool  { return r.Mode != ModeNobody }
func (r Rule) HasAlways() bool { return r.Mode != ModeAll }

// Clone is the rule with lists of its own.
func (r Rule) Clone() Rule {
	r.Never, r.Always = slices.Clone(r.Never), slices.Clone(r.Always)
	return r
}

// allows says whether the rule lets the person by host (p: their card in
// the book, nil none) see or do it.
func (r Rule) allows(p *Person, host string) bool {
	in := func(list []string) bool {
		return slices.Contains(list, Addressed(host)) || p != nil && slices.Contains(list, p.UID)
	}
	switch r.Mode {
	case ModeNobody:
		return in(r.Always)
	case ModeContacts:
		if in(r.Always) {
			return true
		}
		return p != nil && !in(r.Never)
	default:
		return !in(r.Never)
	}
}

// Privacy is the section's rule.
func (s *Store) Privacy(section string) Rule {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings.Privacy[section].Clone()
}

// SetPrivacy keeps the section's rule (one person in one list: Never
// wins where both have them).
func (s *Store) SetPrivacy(section string, r Rule) error {
	r = r.Clone()
	r.Always = slices.DeleteFunc(r.Always, func(w string) bool { return slices.Contains(r.Never, w) })
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settings.Privacy == nil {
		s.settings.Privacy = map[string]Rule{}
	}
	if r.Mode == ModeAll && len(r.Never) == 0 && len(r.Always) == 0 {
		delete(s.settings.Privacy, section)
	} else {
		s.settings.Privacy[section] = r
	}
	err := s.settings.Save()
	s.publishLocked()
	return err
}

// Allows reports whether whoever is at host may see or do what the
// section keeps (PrivPhoto, PrivAbout, PrivBirthday, PrivCalls).
func (s *Store) Allows(section, host string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.allowsLocked(section, host)
}

func (s *Store) allowsLocked(section, host string) bool {
	host = strings.Trim(host, "[]")
	p, _ := s.book.ByHost(host)
	if p != nil && p.UID == s.meLocked() {
		p = nil // our own card's devices are no contacts of ours
	}
	return s.settings.Privacy[section].allows(p, host)
}
