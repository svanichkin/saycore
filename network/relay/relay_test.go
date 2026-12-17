package relay

import (
	"testing"
)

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
