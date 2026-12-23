package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func twoPeople(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	writeCard(t, filepath.Join(dir, "bob.vcf"), "BEGIN:VCARD\nVERSION:3.0\nUID:BOB\nFN:Bob\nitem1.URL:say:[201::1]\nEND:VCARD\n")
	writeCard(t, filepath.Join(dir, "ann.vcf"), "BEGIN:VCARD\nVERSION:3.0\nUID:ANN\nFN:Ann\nitem1.URL:say:[201::2]\nEND:VCARD\n")
	return New(filepath.Join(t.TempDir(), "c.json"), dir, "200::1", "Mac", 7777, nil)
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
