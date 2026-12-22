package contacts

import "log"

// What the people tell of themselves (About) where the book is Apple's:
// Contacts lets no app read or write its notes without Apple's
// own leave (com.apple.developer.contacts.notes), so Say keeps them in its
// settings, by card (Settings.Notes).

// notesOnLocked puts the notes kept on the cards of a book just read.
func (s *Store) notesOnLocked(b *Book) {
	if b.sys.notes { // the book's own
		return
	}
	for _, p := range b.All {
		p.About = s.settings.Notes[p.UID]
	}
}

// keepNoteLocked keeps the card's note (its UID as written).
func (s *Store) keepNoteLocked(p *Person) {
	if s.sys.notes || s.settings.Notes[p.UID] == p.About {
		return
	}
	if p.About == "" {
		delete(s.settings.Notes, p.UID)
	} else {
		if s.settings.Notes == nil {
			s.settings.Notes = map[string]string{}
		}
		s.settings.Notes[p.UID] = p.About
	}
	if err := s.settings.Save(); err != nil {
		log.Printf("[contacts] settings: %v", err)
	}
}
