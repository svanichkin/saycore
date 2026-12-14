package network

import (
	"crypto/ed25519"
	"path/filepath"
	"testing"
)

// The sessions' keys are kept by their addresses, and read again from their
// file; a key not its address' is not taken.
func TestKeys(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "ygg.json")
	loadKeys(cfg)
	pub, _, _ := ed25519.GenerateKey(nil)
	host := AddressOf(pub)
	noteKeys([]ed25519.PublicKey{pub})
	if !pub.Equal(KeyOf(host)) {
		t.Fatal("the key not kept")
	}
	loadKeys(cfg)
	if !pub.Equal(KeyOf(host)) {
		t.Fatal("the key not read again")
	}
	other, _, _ := ed25519.GenerateKey(nil)
	if KeyOf(AddressOf(other)) != nil {
		t.Fatal("a key never seen known")
	}
}
