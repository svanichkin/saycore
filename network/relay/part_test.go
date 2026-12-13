//go:build nobignum

package relay

import (
	"encoding/base64"
	"errors"
	"net"
	"testing"
)

// What cmd/sealpart seals, unseal opens; a relay's part or a wrong key, not.
func TestUnseal(t *testing.T) {
	s, k := seal(t, []byte(`{"role":"say"}`))
	if p := unseal(s, k); p == nil || p.Role != "say" {
		t.Fatal("not opened")
	}
	if unseal(s, base64.StdEncoding.EncodeToString(make([]byte, 32))) != nil {
		t.Fatal("opened with another key")
	}
	if s, k := seal(t, []byte(`{"role":"relay"}`)); unseal(s, k) != nil {
		t.Fatal("the relay's part taken")
	}
	if unseal("", "") != nil {
		t.Fatal("a part from nothing")
	}
}

// An official build's relay is at its sealed address; without one there is
// none, and nothing is asked.
func TestSetAddress(t *testing.T) {
	t.Setenv("SAY_RELAY", "")
	defer SetAddress("", "")
	dial := func(string, int) (net.Conn, error) { t.Fatal("dialled"); return nil, nil }
	if _, err := Which(t.Context(), dial, "200:1::1", []string{"200:1::2"}); !errors.Is(err, ErrUnavailable) || There() {
		t.Fatal("a relay from nothing", err)
	}
	s, k := seal(t, []byte("[200:1::9]:9"))
	if err := SetAddress(s, k); err != nil || !There() {
		t.Fatal("no relay", err)
	}
	if h, p := where(); h != "200:1::9" || p != 9 {
		t.Fatal(h, p)
	}
	if SetAddress(s, base64.StdEncoding.EncodeToString(make([]byte, 32))) == nil {
		t.Fatal("opened with another key")
	}
}
