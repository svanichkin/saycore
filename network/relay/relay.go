// Package relay is Say's side of the relay that wakes phones
// (github.com/svanichkin/relay, on Flux, reached over Yggdrasil): a device
// is woken as it is called (Wake: one with no phone registered there is left
// alone), and the relay asked whether it is there (Ping). Which addresses
// are phones is not asked. The relay makes the push's provider token with Say:
// while a wake is answered it may ask Say to sign one with Say's part of
// the push keys (keyvault), sealed into official builds.
//
// The talking needs keyvault's cryptography, built only with -tags nobignum
// (client.go); without it they say ErrUnavailable (stub.go).
package relay

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"net"
	"os"
	"strconv"
	"sync"
)

// The relay's address ([host]:port, or host) is an official build's, sealed
// into it beside Say's part of the push keys and given here (SetAddress,
// through api.Settings): a build of anyone else's has no relay, asks none
// and shows none. SAY_RELAY points any build at one.
//
// The relay's port is every Say node's (sayproto's docs/protocol.md, «The
// port»).
const defaultPort = 7777

var (
	addressMu sync.Mutex
	address   string
)

// SetAddress opens the relay's address, sealed with key ("": none in this
// build).
func SetAddress(sealed, key string) error {
	a := ""
	if sealed != "" {
		b := open(sealed, key)
		if len(b) == 0 {
			return errors.New("relay: its sealed address does not open")
		}
		a = string(b)
	}
	addressMu.Lock()
	address = a
	addressMu.Unlock()
	return nil
}

// There reports whether this build has a relay to ask.
func There() bool {
	host, _ := where()
	return built && host != ""
}

// open is what cmd/sealpart sealed (AES-GCM, its nonce before it), nil when
// it does not open with key.
func open(sealed, key string) []byte {
	ct, err1 := base64.StdEncoding.DecodeString(sealed)
	k, err2 := base64.StdEncoding.DecodeString(key)
	if err1 != nil || err2 != nil {
		return nil
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil
	}
	g, err := cipher.NewGCM(b)
	if err != nil || len(ct) < g.NonceSize() {
		return nil
	}
	plain, err := g.Open(nil, ct[:g.NonceSize()], ct[g.NonceSize():], nil)
	if err != nil {
		return nil
	}
	return plain
}

// DialFunc dials host:port over Yggdrasil.
type DialFunc func(host string, port int) (net.Conn, error)

// ErrUnavailable: this build cannot talk to the relay (no -tags nobignum, or
// no address of one).
var ErrUnavailable = errors.New("relay: not in this build")

// Refused is the relay's own no (asked too often, say): it was reached and
// it answered.
type Refused string

func (r Refused) Error() string { return "relay: " + string(r) }

// where is the relay's host and port ("": none).
func where() (string, int) {
	v := os.Getenv("SAY_RELAY")
	if v == "" {
		addressMu.Lock()
		v = address
		addressMu.Unlock()
	}
	if h, p, err := net.SplitHostPort(v); err == nil {
		if n, err := strconv.Atoi(p); err == nil {
			return h, n
		}
	}
	return v, defaultPort
}
