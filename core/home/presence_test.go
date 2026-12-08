package home

import (
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/svanichkin/saycore/core/menu"
)

func twoPeople(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	writeCard(t, filepath.Join(dir, "bob.vcf"), "BEGIN:VCARD\nVERSION:3.0\nUID:BOB\nFN:Bob\nitem1.URL:say:[201::1]\nEND:VCARD\n")
	writeCard(t, filepath.Join(dir, "ann.vcf"), "BEGIN:VCARD\nVERSION:3.0\nUID:ANN\nFN:Ann\nitem1.URL:say:[201::2]\nEND:VCARD\n")
	return New(filepath.Join(t.TempDir(), "c.json"), dir, "200::1", 7777)
}

func inList(t *testing.T, a *App, uid string) menu.Item {
	t.Helper()
	for _, it := range a.contactsMenu() {
		if strings.HasPrefix(it.Key, "p:"+uid) {
			return it
		}
	}
	t.Fatalf("no %s in the list", uid)
	return menu.Item{}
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
	if len(a.callable("ANN")) != 1 {
		t.Fatal("Ann cannot be called while being asked")
	}
	close(silent)
	<-round
	if it := inList(t, a, "ANN"); !it.Offline || it.Asking || len(a.callable("ANN")) != 0 {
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
	if it := inList(t, a, "BOB"); !it.Online {
		t.Fatalf("a phone the relay wakes: %+v", it)
	}
}
