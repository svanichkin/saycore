package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/svanichkin/saycore/ghost"
)

// Ghost mode kept beside the settings moves on to the card its address is
// on; one of no card stays. The person's switch writes all their devices.
func TestGhostsToCards(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(filepath.Join(filepath.Dir(conf), "c-ghost.json"), []byte(`{"for":{"201::1":true,"201::9":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	writeCard(t, filepath.Join(dir, "bob.vcf"), "BEGIN:VCARD\nVERSION:3.0\nUID:BOB\nFN:Bob\nitem1.URL:say://[201::1]\nitem2.URL:say://[201::2]\nEND:VCARD\n")
	a := New(conf, dir, "200::1", "Mac", 7777, nil)
	for end := time.Now().Add(5 * time.Second); !a.Store().Ghost("201::1") || ghost.For("201::1"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not moved on to the card")
		}
	}
	if !ghost.For("201::9") || !a.Ghost("201::9") || a.Ghost("201::2") {
		t.Fatal("another address's ghost mode")
	}
	a.SetPersonGhost("BOB", false)
	if a.PersonGhost("BOB") {
		t.Fatal("not turned off")
	}
	a.SetPersonGhost("BOB", true)
	if !a.Store().Ghost("201::1") || !a.Store().Ghost("201::2") {
		t.Fatal("not turned on for all their devices")
	}
}
