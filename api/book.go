// The address book and the folder of cards where only the app reaches them
// (Android's: its own code, not a library's).
package api

import "github.com/svanichkin/saycore/contacts"

// AddressBook is the system's address book reached by the app
// (contacts.AppBook: what each gives and takes).
type AddressBook interface {
	Status() int // 0 not asked, 1 granted, 2 denied, asking nothing
	Ask() bool   // asks the user, waits for the answer
	Read() string
	Write(card string) string
	Photo(id string) []byte
	Follow(on bool) // AddressBookChanged to be called when the book changes
}

// SetAddressBook gives Say the system's address book, before StartApp: used
// once the user chose it.
func SetAddressBook(b AddressBook) { contacts.SetSystemBook(b) }

// AddressBookChanged: the book given changed, by whatever program.
func AddressBookChanged() { contacts.AppBookChanged() }

// CardsFolder is a folder of cards chosen in the system, reached by the app
// (contacts.FarFolder).
type CardsFolder interface {
	List() (string, error) // its files, JSON: [{"name", "size", "modified"}]
	Read(name string) ([]byte, error)
	Write(name string, data []byte) error
	Delete(name string) error
}

// SetCardsFolder: the cards are in the folder key names, as chosen at an
// earlier start; before StartApp.
func SetCardsFolder(key string, f CardsFolder) { contacts.SetFarFolder(key, f) }

// UseCardsFolder makes a folder just chosen where the contacts are; an
// error: it is not reached, all stays as it was.
func UseCardsFolder(key string, f CardsFolder) error {
	a, err := TheApp()
	if err != nil {
		return err
	}
	return a.Store().UseFar(key, f)
}

// OwnCardsFolder makes the app's own folder where the contacts are again.
func OwnCardsFolder() error {
	a, err := TheApp()
	if err != nil {
		return err
	}
	return a.Store().UseFar("", nil)
}

// SyncCardsFolder takes what changed in the folder chosen (the app returned
// to).
func SyncCardsFolder() {
	if a, err := TheApp(); err == nil {
		go a.Store().SyncFar()
	}
}
