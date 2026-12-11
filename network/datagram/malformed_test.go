package datagram

import (
	"testing"
	"time"
)

func TestIndex(t *testing.T) {
	epoch := time.Now()
	if Index(epoch, epoch.Add(-time.Second)) != 0 {
		t.Fatal("before the epoch")
	}
	if Index(epoch, epoch.Add(5*Tick)) != 5 {
		t.Fatal("five ticks")
	}
	if Index(epoch.Add(-time.Second), time.Time{}) == 0 { // now
		t.Fatal("now")
	}
}

// Bundles and video heads that are not: refused, whatever is wrong.
func TestMalformed(t *testing.T) {
	for _, p := range [][]byte{
		{1},    // too short
		{0, 1}, // no frames
		{BundleMax + 1, 1},
		{2, 0, 1}, // a frame of no length
		{2, 0x80}, // a length cut short
		{2, 5, 1}, // a frame longer than the rest
		{2, 1, 1}, // the last frame of nothing
	} {
		if _, err := SplitBundle(p); err == nil {
			t.Errorf("% x taken", p)
		}
	}
	for _, p := range [][]byte{
		{1},                        // too short
		{1, 0x80},                  // a flag not known
		{1, FlagVoice, 0},          // the voice's index cut short
		{1, FlagVoice, 0, 0, 9},    // the voice longer than the rest
		{1, FlagVoice, 0, 0, 1, 0}, // a bundle that is not
	} {
		if _, _, _, _, err := SplitVideoHead(p); err == nil {
			t.Errorf("% x taken", p)
		}
	}
}
