//go:build (linux && !android) || freebsd || netbsd

package contacts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// The system's address book on a GNOME desktop: Evolution's data server (GNOME
// Contacts and Evolution show it, the accounts' books with it), spoken to
// over the session's bus. Its cards are vCards, written as those in a folder
// are. A card's id is its book's and its own: book/card.

const (
	edsName    = "org.gnome.evolution.dataserver."
	edsPath    = "/org/gnome/evolution/dataserver/"
	edsBook    = edsName + "AddressBook"
	edsView    = edsName + "AddressBookView"
	edsSources = dbus.ObjectPath(edsPath + "SourceManager")
	edsNew     = "system-address-book" // the desktop's own: new cards go there
	edsAll     = `(contains "x-evolution-any-field" "")`
	edsWait    = 20 * time.Second
	edsAsk     = 2 * time.Second // is it there at all
)

var accessTook time.Duration

func systemBook() osBook {
	e := &eds{}
	return osBook{
		available: e.available,
		status: func() int {
			if e.available() {
				return Granted // the desktop asks nobody
			}
			return Denied
		},
		access: e.available,
		read:   func() ([]byte, error) { return again(e, e.read) },
		me:     func() (string, error) { return "", nil },
		write: func(in []byte) ([]byte, error) {
			return again(e, func() ([]byte, error) { return e.write(in) })
		},
		photo: func(id string) []byte {
			b, err := again(e, func() ([]byte, error) { return e.photo(id) })
			if err != nil {
				log.Printf("[contacts] a picture from the system's book: %v", err)
			}
			return b
		},
		watch:  e.watch,
		notes:  true,
		chosen: true,
		shows:  func(dir string) bool { return len(kdeBooks(dir)) > 0 },
		tell:   kdeTell,
	}
}

type eds struct {
	once  sync.Once
	there bool
	names [2]string // the bus names: the sources', the books'
	mu    sync.Mutex
	conn  *dbus.Conn
	books map[string]dbus.BusObject // those opened, by their source
}

// available: a session's bus with the data server on it (not started for
// the asking).
func (e *eds) available() bool {
	e.once.Do(func() {
		addr := sessionBus()
		if addr == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), edsAsk)
		defer cancel()
		conn, err := dbus.Connect(addr, dbus.WithContext(ctx))
		if err != nil {
			return
		}
		defer conn.Close()
		var names []string
		if conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.ListActivatableNames", 0).Store(&names) != nil {
			return
		}
		e.names = [2]string{newest(names, "Sources"), newest(names, "AddressBook")}
		e.there = e.names[0] != "" && e.names[1] != ""
	})
	return e.there
}

// sessionBus is the session's bus's address ("": none; none is started).
func sessionBus() string {
	if a := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); a != "" && a != "autolaunch:" {
		return a
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		if _, err := os.Stat(filepath.Join(dir, "bus")); err == nil {
			return "unix:path=" + filepath.Join(dir, "bus")
		}
	}
	return ""
}

// newest is the service of that kind with the greatest version in its name
// (AddressBook10).
func newest(names []string, kind string) string {
	best, name := -1, ""
	for _, n := range names {
		v, ok := strings.CutPrefix(n, edsName+kind)
		if !ok {
			continue
		}
		if k, err := strconv.Atoi(v); err == nil && k > best {
			best, name = k, n
		}
	}
	return name
}

// again does f, and once more on a new connection where the first failed
// (the server started anew: the books opened are gone with it).
func again(e *eds, f func() ([]byte, error)) ([]byte, error) {
	if !e.available() {
		return nil, ErrNoAccess
	}
	b, err := f()
	var said dbus.Error
	if err != nil && !errors.Is(err, context.DeadlineExceeded) && (!errors.As(err, &said) || strings.HasPrefix(said.Name, "org.freedesktop.DBus.Error.")) {
		e.drop()
		b, err = f()
	}
	return b, err
}

// drop forgets the connection and what was opened on it.
func (e *eds) drop() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.conn != nil {
		e.conn.Close()
	}
	e.conn, e.books = nil, nil
}

func (e *eds) connected() (*dbus.Conn, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.conn != nil && e.conn.Connected() {
		return e.conn, nil
	}
	conn, err := dbus.Connect(sessionBus())
	if err != nil {
		return nil, err
	}
	e.conn, e.books = conn, map[string]dbus.BusObject{}
	return conn, nil
}

func call(o dbus.BusObject, method string, args ...any) *dbus.Call {
	ctx, cancel := context.WithTimeout(context.Background(), edsWait)
	defer cancel()
	return o.CallWithContext(ctx, method, 0, args...)
}

// sources are the books turned on, the desktop's own first. A directory
// asked over the network (LDAP) is not a list of people: left out.
func (e *eds) sources(conn *dbus.Conn) ([]string, error) {
	var all map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := call(conn.Object(e.names[0], edsSources), "org.freedesktop.DBus.ObjectManager.GetManagedObjects").Store(&all); err != nil {
		return nil, err
	}
	type source struct {
		parent  string
		on, has bool
	}
	found := map[string]source{}
	for _, o := range all {
		s := o[edsName+"Source"]
		uid, _ := s["UID"].Value().(string)
		data, _ := s["Data"].Value().(string)
		if uid == "" {
			continue
		}
		book := keyIn(data, "Address Book", "BackendName")
		found[uid] = source{keyIn(data, "Data Source", "Parent"), keyIn(data, "Data Source", "Enabled") != "false", book != "" && book != "ldap"}
	}
	var out []string
	for uid, s := range found {
		on := s.has
		for p, n := s, 0; on && n < 8; n++ { // an account turned off takes its books with it
			on = p.on
			next, ok := found[p.parent]
			if !ok {
				break
			}
			p = next
		}
		if on {
			out = append(out, uid)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		if (a == edsNew) != (b == edsNew) {
			if a == edsNew {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	return out, nil
}

// keyIn is a key's value in a group of a key file ("": none).
func keyIn(data, group, key string) string {
	in := false
	for _, l := range strings.Split(data, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			in = l == "["+group+"]"
			continue
		}
		if k, v, ok := strings.Cut(l, "="); in && ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// book is a source's book, opened.
func (e *eds) book(conn *dbus.Conn, uid string) (dbus.BusObject, error) {
	e.mu.Lock()
	b := e.books[uid]
	e.mu.Unlock()
	if b != nil {
		return b, nil
	}
	var path, name string
	if err := call(conn.Object(e.names[1], edsPath+"AddressBookFactory"), edsName+"AddressBookFactory.OpenAddressBook", uid).Store(&path, &name); err != nil {
		return nil, err
	}
	b = conn.Object(name, dbus.ObjectPath(path))
	if err := call(b, edsBook+".Open").Err; err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.conn == conn {
		e.books[uid] = b
	}
	e.mu.Unlock()
	return b, nil
}

func (e *eds) read() ([]byte, error) {
	start := time.Now()
	conn, err := e.connected()
	if err != nil {
		return nil, err
	}
	uids, err := e.sources(conn)
	if err != nil {
		return nil, err
	}
	d := osBookData{People: []osPerson{}}
	for _, uid := range uids {
		var cards []string
		b, err := e.book(conn, uid)
		if err == nil {
			err = call(b, edsBook+".GetContactList", edsAll).Store(&cards)
		}
		if err != nil {
			if uid == edsNew {
				return nil, err
			}
			log.Printf("[contacts] the system's book %s: %v", uid, err) // an account not reached: the others all the same
			continue
		}
		for _, v := range cards {
			for _, c := range parseCards([]byte(v)) {
				if c.get("X-EVOLUTION-LIST") != "TRUE" {
					d.People = append(d.People, edsPerson(uid, c))
				}
			}
		}
	}
	d.Timing = fmt.Sprintf("%d books, %v", len(uids), time.Since(start).Round(time.Millisecond))
	return json.Marshal(d)
}

func edsPerson(book string, c *card) osPerson {
	p := personOf(c, "")
	op := osPerson{ID: book + "/" + p.UID, Given: p.Given, Family: p.Family, Middle: p.Middle, Nick: p.Nick, Name: p.fn,
		Note: p.About, Birthday: p.Birthday, Photo: p.photoTag != "" || photoFile(c) != ""}
	for _, dev := range p.Devices {
		op.URL = append(op.URL, osURL{Label: dev.Label, URL: dev.Link()})
	}
	return op
}

// photoFile is the file the card's picture is in: the server puts a picture
// given to it there ("": none).
func photoFile(c *card) string {
	for _, pr := range c.props {
		if pr.name != "PHOTO" {
			continue
		}
		if u, err := url.Parse(unescape(pr.value)); err == nil && u.Scheme == "file" {
			return u.Path
		}
	}
	return ""
}

// cardAt is the card id and the book it is in.
func (e *eds) cardAt(id string) (dbus.BusObject, *card, error) {
	conn, err := e.connected()
	if err != nil {
		return nil, nil, err
	}
	i := strings.Index(id, "/")
	if i < 0 {
		return nil, nil, errors.New("no such card")
	}
	b, err := e.book(conn, id[:i])
	if err != nil {
		return nil, nil, err
	}
	var v string
	if err := call(b, edsBook+".GetContact", id[i+1:]).Store(&v); err != nil {
		return nil, nil, err
	}
	cs := parseCards([]byte(v))
	if len(cs) == 0 {
		return nil, nil, errors.New("no such card")
	}
	return b, cs[0], nil
}

func (e *eds) photo(id string) ([]byte, error) {
	_, c, err := e.cardAt(id)
	if err != nil {
		return nil, err
	}
	if file := photoFile(c); file != "" {
		return os.ReadFile(file)
	}
	return c.photoData(), nil
}

// write writes a card's names, note, birthday, picture and Say addresses,
// its other lines kept; one without an id is made in the desktop's own book.
func (e *eds) write(in []byte) ([]byte, error) {
	var op osPerson
	if err := json.Unmarshal(in, &op); err != nil {
		return nil, err
	}
	var b dbus.BusObject
	c := &card{props: []prop{{name: "VERSION", value: "3.0"}}}
	if op.ID != "" {
		var err error
		if b, c, err = e.cardAt(op.ID); err != nil {
			return nil, err
		}
	}
	p := personOf(c, "")
	p.Given, p.Family, p.Middle, p.Nick, p.About, p.Birthday, p.Devices = op.Given, op.Family, op.Middle, op.Nick, op.Note, op.Birthday, nil
	for _, u := range op.URL {
		if d, ok := deviceOf(prop{name: "URL", value: u.URL}); ok {
			d.Label = u.Label
			p.Devices = addDevice(p.Devices, d)
		}
	}
	writeNames(c, p)
	writeAbout(c, p)
	writeDevices(c, p)
	if op.Image != nil {
		writePhoto(c, *op.Image)
	}
	var v strings.Builder
	c.write(&v)
	id := op.ID
	if b != nil {
		if err := edsChange(b, "ModifyContacts", []string{v.String()}); err != nil {
			return nil, err
		}
	} else {
		conn, err := e.connected()
		if err != nil {
			return nil, err
		}
		if b, err = e.book(conn, edsNew); err != nil {
			return nil, err
		}
		var made []string
		if err := edsChange(b, "CreateContacts", []string{v.String()}, &made); err != nil {
			return nil, err
		}
		if len(made) == 0 {
			return nil, errors.New("not saved")
		}
		id = edsNew + "/" + made[0]
	}
	return json.Marshal(map[string]string{"id": id})
}

// edsChange writes cards: with how a change made meanwhile elsewhere is taken
// (0: the later one stays), which the servers of before (3.34) take none of.
func edsChange(b dbus.BusObject, method string, cards []string, out ...any) error {
	err := call(b, edsBook+"."+method, cards, uint32(0)).Store(out...)
	var said dbus.Error
	if errors.As(err, &said) && said.Name == "org.freedesktop.DBus.Error.InvalidArgs" {
		err = call(b, edsBook+"."+method, cards).Store(out...)
	}
	return err
}

// ----- Its changes -----

// watch tells changed whenever a card changes in a book turned on, or the
// books themselves do. The server ended (or not there yet): tried again.
func (e *eds) watch(changed func()) (stop func()) {
	if !e.available() {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for first := true; ctx.Err() == nil; first = false {
			if !first {
				changed() // what was missed meanwhile
			}
			if err := e.follow(ctx, changed); err != nil && ctx.Err() == nil {
				log.Printf("[contacts] the system's book is not followed: %v", err)
				select {
				case <-ctx.Done():
				case <-time.After(edsWait):
				}
			}
		}
	}()
	return cancel
}

// follow follows the books until they are others (nil), ctx is done, or
// they are not reached.
func (e *eds) follow(ctx context.Context, changed func()) error {
	conn, err := dbus.Connect(sessionBus(), dbus.WithContext(ctx))
	if err != nil {
		return err
	}
	defer conn.Close()
	own := &eds{names: e.names, conn: conn, books: map[string]dbus.BusObject{}}
	heard := make(chan *dbus.Signal, 64)
	conn.Signal(heard)
	for _, m := range [][]dbus.MatchOption{
		{dbus.WithMatchObjectPath(edsSources), dbus.WithMatchInterface("org.freedesktop.DBus.ObjectManager")},
		{dbus.WithMatchInterface(edsView), dbus.WithMatchPathNamespace(dbus.ObjectPath(strings.TrimSuffix(edsPath, "/")))},
		{dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, e.names[1])},
	} {
		if err := conn.AddMatchSignalContext(ctx, m...); err != nil {
			return err
		}
	}
	uids, err := own.sources(conn)
	if err != nil {
		return err
	}
	views := map[dbus.ObjectPath]bool{}
	for _, uid := range uids {
		b, err := own.book(conn, uid)
		var path dbus.ObjectPath
		if err == nil {
			err = call(b, edsBook+".GetView", edsAll).Store(&path)
		}
		if err != nil {
			log.Printf("[contacts] the system's book %s is not followed: %v", uid, err)
			continue
		}
		v := conn.Object(b.Destination(), path)
		call(v, edsView+".SetFieldsOfInterest", []string{"UID"})
		call(v, edsView+".SetFlags", uint32(0)) // not what is there already
		if err := call(v, edsView+".Start").Err; err != nil {
			return err
		}
		views[path] = true
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case s, ok := <-heard:
			switch {
			case !ok:
				return errors.New("the bus is gone")
			case s.Path == edsSources: // a book more, or less
				return nil
			case s.Name == "org.freedesktop.DBus.NameOwnerChanged":
				if owner, _ := s.Body[2].(string); owner == "" {
					return errors.New("the server ended")
				}
			case views[s.Path] && strings.HasPrefix(s.Name, edsView+".Objects"):
				changed()
			}
		}
	}
}
