package app

import (
	"path/filepath"
	"testing"
)

// A card given in a call waits among the pending ones.
func TestTakeCard(t *testing.T) {
	a := New(filepath.Join(t.TempDir(), "c.json"), t.TempDir(), "200::1", "Mac", 7777, nil)
	card := []byte("BEGIN:VCARD\nVERSION:3.0\nUID:ANN\nFN:Ann\nitem1.URL:say:[201::2]\nEND:VCARD\n")
	a.TakeCard("201::2", card)
	eventually(t, "the card pending", func() bool {
		ps := a.Store().Snapshot().Pending
		return len(ps) == 1 && ps[0].From == "201::2"
	})
}
