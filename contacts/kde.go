//go:build (linux && !android) || freebsd || netbsd

package contacts

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// KDE's address book (KAddressBook, Kontact show it) is a folder of cards
// too: its «Personal Contacts» keep them, a card a file, where Say's folder
// is by default (~/.local/share/contacts). So the two are one book, and only
// this is to be done: Akonadi, which reads the folder for KDE, is told when
// its files are others, for it does not look by itself; and a card Say
// writes gets another file's name (renewLocked), for one Akonadi has read
// it does not read again under the same.

const (
	kdeControl  = "org.freedesktop.Akonadi.Control"
	kdeResource = "org.freedesktop.Akonadi.Resource."
	kdeKind     = "akonadi_contacts_resource"
	kdeAgain    = 30 * time.Second // the bus gone: asked for again
)

// kdeBooks are KDE's books (their ids in Akonadi) kept in dir, by its
// settings: Akonadi may not run.
func kdeBooks(dir string) []string {
	conf := os.Getenv("XDG_CONFIG_HOME")
	home, _ := os.UserHomeDir()
	if conf == "" {
		conf = filepath.Join(home, ".config")
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(home, ".local", "share")
	}
	agents, err := os.ReadFile(filepath.Join(conf, "akonadi", "agentsrc"))
	if err != nil {
		return nil
	}
	ours, err := os.Stat(dir)
	if err != nil {
		return nil
	}
	var ids []string
	for line := range strings.Lines(string(agents)) {
		id, kind, ok := strings.Cut(strings.TrimSpace(line), `\AgentType=`)
		if !ok || kind != kdeKind {
			continue
		}
		path := filepath.Join(data, "contacts") // not written there while it is the default
		rc, _ := os.ReadFile(filepath.Join(conf, id+"rc"))
		for line := range strings.Lines(string(rc)) {
			key, v, _ := strings.Cut(strings.TrimSpace(line), "=")
			if key != "Path" && key != "Path[$e]" {
				continue
			}
			path = strings.TrimPrefix(os.Expand(v, func(name string) string {
				switch name {
				case "HOME":
					return home
				case "QT_DATA_HOME", "XDG_DATA_HOME":
					return data
				}
				return os.Getenv(name)
			}), "file://")
		}
		if theirs, err := os.Stat(path); err == nil && os.SameFile(ours, theirs) {
			ids = append(ids, id)
		}
	}
	return ids
}

// kdeTell has Akonadi read dir as it is now, each time it starts, and when
// the folder was read again with files of other names (told). Nothing where
// KDE does not show dir.
func kdeTell(dir string) (told, stop func()) {
	ids := kdeBooks(dir)
	if len(ids) == 0 || sessionBus() == "" {
		return nil, func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	read := make(chan struct{}, 1)
	go func() {
		for ctx.Err() == nil {
			if err := kdeFollow(ctx, dir, ids, read); err != nil && ctx.Err() == nil {
				log.Printf("[contacts] KDE's address book: %v", err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(kdeAgain):
			}
		}
	}()
	return func() {
		select {
		case read <- struct{}{}:
		default: // to be told already
		}
	}, cancel
}

func kdeFollow(ctx context.Context, dir string, ids []string, read <-chan struct{}) error {
	conn, err := dbus.Connect(sessionBus(), dbus.WithContext(ctx))
	if err != nil {
		return err
	}
	defer conn.Close()
	heard := make(chan *dbus.Signal, 16)
	conn.Signal(heard)
	for _, id := range ids {
		if err := conn.AddMatchSignalContext(ctx, dbus.WithMatchInterface("org.freedesktop.DBus"),
			dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, kdeResource+id)); err != nil {
			return err
		}
	}
	tell := func() { // not started for this: it reads the folder when it starts, told so then
		for _, id := range ids {
			conn.Object(kdeControl, "/AgentManager").CallWithContext(ctx, "org.freedesktop.Akonadi.AgentManager.agentInstanceSynchronize",
				dbus.FlagNoAutoStart|dbus.FlagNoReplyExpected, id)
		}
	}
	names := cardFiles(dir)
	tell()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-read:
			if now := cardFiles(dir); !slices.Equal(now, names) {
				names = now
				tell()
			}
		case s, ok := <-heard:
			if !ok {
				return dbus.ErrClosed
			}
			if len(s.Body) == 3 && s.Body[2] != "" { // it is there: started
				tell()
			}
		}
	}
}

// cardFiles are the names of the files of cards in dir.
func cardFiles(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if strings.EqualFold(filepath.Ext(e.Name()), ".vcf") {
			names = append(names, e.Name())
		}
	}
	return names
}
