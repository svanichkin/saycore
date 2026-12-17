package relay

import (
	"encoding/hex"
	"testing"
	"time"
)

// The relay's hash (its work_test.go has the same vector).
func TestWorkVector(t *testing.T) {
	h := workHash("200:1::1", "wake", 29000000, 12345)
	if got := hex.EncodeToString(h[:]); got != "d05bf7151c543d6bca35aa12489ac281fe59427be1d0f9d74578e3bab78099f4" {
		t.Fatal(got)
	}
}

func TestMakeWork(t *testing.T) {
	now := time.Now()
	m, n := makeWork("200:1::1", "which", now)
	if m != now.Unix()/60 || zeroBits(workHash("200:1::1", "which", m, n)) < workBits {
		t.Fatal("no work", m, n)
	}
	// The relay takes each work once: two asks of a minute, two works.
	if _, n2 := makeWork("200:1::1", "which", now); n2 == n {
		t.Fatal("the same work twice")
	}
}

func TestWhere(t *testing.T) {
	t.Setenv("SAY_RELAY", "")
	if h, _ := where(); h != "" || There() { // a build without the sealed address: no relay
		t.Fatal(h)
	}
	t.Setenv("SAY_RELAY", "[200:1::1]:9")
	if h, p := where(); h != "200:1::1" || p != 9 {
		t.Fatal(h, p)
	}
}
