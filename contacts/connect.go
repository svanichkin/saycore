package contacts

import (
	"errors"
	"log"
)

// The system's book connected where the contacts were in a folder: our
// card goes there at once (to the card of the same name, else a new one)
// and stays ours; the others with Say addresses go when the user says so
// (MoveFolder). The folder's files stay as they were: a copy.

// ConnectSystem makes the system's book where the contacts come from (the
// system asks the user for access the first time), our card in the folder
// taken there. It returns how many other cards with Say addresses the
// folder has (MoveFolder takes them).
func (s *Store) ConnectSystem() (others int, err error) {
	if !s.sys.access() {
		return 0, ErrNoAccess
	}
	b, err := s.sys.load() // read before the lock: it takes a moment
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	folder := s.book
	if folder.os {
		if folder, err = Load(s.dirLocked()); err != nil {
			folder = &Book{}
		}
	}
	me := folder.ByUID(folder.Me)
	s.settings.Source = "os"
	if err := s.settings.Save(); err != nil {
		return 0, err
	}
	s.notesOnLocked(b)
	s.book, s.ready = b, true
	if me != nil {
		s.takeMeLocked(me, cardPhoto(me))
	}
	s.readLocked()
	s.watchLocked()
	for _, p := range folder.People {
		if me == nil || p.UID != me.UID {
			others++
		}
	}
	return others, nil
}

// MoveFolder writes the folder's cards with Say addresses (ours aside:
// ConnectSystem took it) into the system's book, each to the card of the
// same name there, else a new one; the files stay. It returns how many
// went.
func (s *Store) MoveFolder() (moved int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.book.os {
		return 0, errors.New("the contacts are in a folder")
	}
	folder, err := Load(s.dirLocked())
	if err != nil {
		return 0, err
	}
	for _, p := range folder.People {
		if p.UID == folder.Me {
			continue
		}
		if _, e := s.takeLocked(p, cardPhoto(p)); e != nil {
			if err == nil {
				err = e
			}
			continue
		}
		moved++
	}
	s.readLocked()
	return moved, err
}

// takeMeLocked takes our card from where the contacts were into the book.
func (s *Store) takeMeLocked(me *Person, photo []byte) {
	uid, err := s.takeLocked(me, photo)
	if err == nil {
		err = s.takeAsMeLocked(uid)
	}
	if err != nil {
		log.Printf("[contacts] our card not taken along: %v", err)
	}
}

// cardPhoto is the picture on a folder's card.
func cardPhoto(p *Person) []byte {
	if p.c == nil {
		return nil
	}
	return p.c.photoData()
}

// takeLocked writes a card from elsewhere into the book: on the card of the
// same name (its names kept, the addresses added, what it lacks of
// About, the birthday and the picture taken), else as a new one. It
// returns the card's UID in the book.
func (s *Store) takeLocked(p *Person, photo []byte) (string, error) {
	uid := ""
	want := nameWords(p)
	for _, q := range s.book.All {
		if len(want) > 0 && sameWords(want, nameWords(q)) {
			uid = q.UID
			break
		}
	}
	return s.updateLocked(uid, func(q *Person) {
		if uid == "" {
			q.Given, q.Family, q.Middle, q.fn = p.Given, p.Family, p.Middle, p.fn
		}
		if q.Nick == "" {
			q.Nick = p.Nick
		}
		if q.About == "" {
			q.About = p.About
		}
		if q.Birthday == "" {
			q.Birthday = p.Birthday
		}
		for _, d := range p.Devices {
			if !q.Has(d.Host) {
				if other, _ := s.book.ByHost(d.Host); other == nil {
					d.Label = freeLabel(q.Devices, d.Label)
					q.Devices = append(q.Devices, d)
					q.SetGhost(d.Host, p.Ghost(d.Host))
				}
			}
		}
		if len(photo) > 0 && q.photoTag == "" {
			q.SetPhoto(photo)
			q.SetFace(p.face)
		}
	})
}
