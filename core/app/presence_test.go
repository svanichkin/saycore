package app

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/svanichkin/saycore/contacts"
)

func twoPeople(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	writeCard(t, filepath.Join(dir, "bob.vcf"), "BEGIN:VCARD\nVERSION:3.0\nUID:BOB\nFN:Bob\nitem1.URL:say:[201::1]\nEND:VCARD\n")
	writeCard(t, filepath.Join(dir, "ann.vcf"), "BEGIN:VCARD\nVERSION:3.0\nUID:ANN\nFN:Ann\nitem1.URL:say:[201::2]\nEND:VCARD\n")
	return New(filepath.Join(t.TempDir(), "c.json"), dir, "200::1", "Mac", 7777, nil)
}

// dot is a person's as an app shows it: online (green), offline (red),
// asking (grey: being asked).
type dot struct{ Online, Offline, Asking bool }

func inList(t *testing.T, a *App, uid string) dot {
	t.Helper()
	sn := a.Store().Snapshot()
	p := sn.ByUID(uid)
	if p == nil {
		t.Fatalf("no %s in the book", uid)
	}
	return dot{a.PersonOnline(p, sn.Self), a.PersonOffline(p, sn.Self), a.PersonAsking(p, sn.Self)}
}

func writeCard(t *testing.T, path, card string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(card), 0o644); err != nil {
		t.Fatal(err)
	}
}

// eventually waits for cond (the book read again aside).
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second) // the work for the relay takes seconds on a busy machine
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Who answers is green at once, while another is still being asked: grey,
// not red; red once they did not answer.
func TestAnswersShownAsTheyCome(t *testing.T) {
	a := twoPeople(t)
	if it := inList(t, a, "BOB"); !it.Asking || it.Offline || it.Online {
		t.Fatalf("before anyone was asked: %+v", it)
	}
	silent := make(chan struct{})
	round := make(chan struct{})
	go func() {
		a.AskPresence(func(host string, _ int) bool {
			if host == "201::1" {
				return true
			}
			<-silent
			return false
		})
		close(round)
	}()
	eventually(t, "Bob green while Ann is being asked", func() bool { return inList(t, a, "BOB").Online })
	if it := inList(t, a, "ANN"); !it.Asking || it.Offline {
		t.Fatalf("Ann while being asked: %+v", it)
	}
	if len(a.Callable("ANN")) != 1 {
		t.Fatal("Ann cannot be called while being asked")
	}
	close(silent)
	<-round
	if it := inList(t, a, "ANN"); !it.Offline || it.Asking || len(a.Callable("ANN")) != 0 {
		t.Fatalf("Ann did not answer: %+v", it)
	}
}

// One that did not answer may be a phone asleep: grey until the relay was
// asked; red when it does not answer either.
func TestGreyUntilTheRelayWasAsked(t *testing.T) {
	a := twoPeople(t)
	relay := make(chan struct{})
	a.SetRelayDial(func(string, int) (net.Conn, error) {
		<-relay
		return nil, errors.New("no relay")
	})
	a.AskPresence(func(string, int) bool { return false })
	if it := inList(t, a, "BOB"); !it.Asking || it.Offline {
		t.Fatalf("while the relay is being asked: %+v", it)
	}
	close(relay)
	eventually(t, "Bob red once the relay did not answer", func() bool { return inList(t, a, "BOB").Offline })
	a.notePhones(map[string]bool{"201::1": true})
	a.noteRelay(true)
	if it := inList(t, a, "BOB"); !it.Online {
		t.Fatalf("a phone the relay wakes: %+v", it)
	}
}

// As Say starts, a relay not reached tells nothing: grey, and asked again at
// once, not a while later.
func TestRelayNotReachedAtTheStart(t *testing.T) {
	a := twoPeople(t)
	a.presenceFrom = time.Now()
	asked := make(chan struct{}, 8)
	a.SetRelayDial(func(string, int) (net.Conn, error) {
		asked <- struct{}{}
		return nil, errors.New("no route yet")
	})
	for round := range 2 {
		a.AskPresence(func(string, int) bool { return false })
		select {
		case <-asked:
		case <-time.After(30 * time.Second):
			t.Fatalf("round %d: the relay not asked", round)
		}
		eventually(t, "the relay's failure seen", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return !a.phonesAsking })
		if it := inList(t, a, "BOB"); !it.Asking || it.Offline {
			t.Fatalf("round %d: Bob with the relay not reached yet: %+v", round, it)
		}
	}
}

// A phone the relay wakes is green at the next start, before anything was
// asked, and woken for a call; one it wakes no more is forgotten.
func TestPhonesRemembered(t *testing.T) {
	conf, dir := filepath.Join(t.TempDir(), "c.json"), t.TempDir()
	writeCard(t, filepath.Join(dir, "bob.vcf"), "BEGIN:VCARD\nVERSION:3.0\nUID:BOB\nFN:Bob\nitem1.URL:say:[201::1]\nEND:VCARD\n")
	New(conf, dir, "200::1", "Mac", 7777, nil).notePhones(map[string]bool{"201::1": true, "201::2": false})
	a := New(conf, dir, "200::1", "Mac", 7777, nil)
	if it := inList(t, a, "BOB"); !it.Online {
		t.Fatalf("a phone known from before: %+v", it)
	}
	if w := a.ToWake(t.Context(), []contacts.Device{{Host: "201::1"}, {Host: "201::2"}}); !w[0] || w[1] {
		t.Fatalf("woken: %v", w)
	}
	a.AskPresence(func(string, int) bool { return false }) // asleep: it does not answer itself
	if it := inList(t, a, "BOB"); !it.Online {
		t.Fatalf("a phone asleep: %+v", it)
	}
	a.notePhones(map[string]bool{"201::1": false})
	if it := inList(t, New(conf, dir, "200::1", "Mac", 7777, nil), "BOB"); it.Online {
		t.Fatalf("a phone no more: %+v", it)
	}
}
