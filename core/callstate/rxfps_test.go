package callstate

import (
	"testing"
	"time"
)

func TestFrameCount(t *testing.T) {
	var c frameCount
	now := time.Now()
	for i := 0; i <= 30; i++ {
		c.note(now.Add(time.Duration(i) * time.Second / 30))
	}
	if c.perSec != 30 && c.perSec != 31 {
		t.Fatalf("30 frames a second counted as %d", c.perSec)
	}
}
