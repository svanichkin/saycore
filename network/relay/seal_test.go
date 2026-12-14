package relay

import (
	"crypto/ed25519"
	"strings"
	"testing"
)

// A note sealed for a key is opened by it alone; a wake with none is not.
func TestSeal(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	data, err := Seal(pub, "201:325b::1")
	if err != nil || !strings.HasPrefix(data, sealed) || len(data) > 2048 {
		t.Fatalf("sealed %q: %v", data, err)
	}
	if note, err := Open(priv, data); err != nil || note != "201:325b::1" {
		t.Fatalf("opened %q: %v", note, err)
	}
	if _, err := Open(other, data); err == nil {
		t.Fatal("opened by another key")
	}
	if _, err := Open(priv, "0123456789abcdef"); err == nil {
		t.Fatal("a random call number opened")
	}
}
