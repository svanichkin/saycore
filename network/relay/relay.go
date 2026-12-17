// Package relay is Say's side of the relay that wakes phones
// (github.com/svanichkin/relay, on Flux, reached over Yggdrasil): which of
// some addresses are phones a push wakes (Which), and waking one before
// it is called (Wake). The relay makes the push's provider token with Say:
// while a wake is answered it may ask Say to sign one with Say's part of
// the push keys (keyvault), sealed into official builds.
//
// The talking needs keyvault's cryptography, built only with -tags nobignum
// (client.go); without it Which and Wake say ErrUnavailable (stub.go).
package relay

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math/bits"
	"math/rand/v2"
	"net"
	"os"
	"strconv"
	"sync"
	"time"
)

// The relay's address ([host]:port, or host) is an official build's, sealed
// into it beside Say's part of the push keys and given here (SetAddress,
// through api.Settings): a build of anyone else's has no relay, asks none
// and shows none. SAY_RELAY points any build at one.
const defaultPort = 7700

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

// Work, as the relay asks it (relay's work.go: the same hash, the same
// bits): a number whose hash with our address, the op and the minute
// begins with workBits zero bits, some million hashes.
const workBits = 20

func workHash(caller, op string, minute int64, nonce uint64) [32]byte {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], nonce)
	return sha256.Sum256([]byte(caller + "|" + op + "|" + strconv.FormatInt(minute, 10) + "|" + string(n[:])))
}

func zeroBits(h [32]byte) int {
	z := 0
	for _, b := range h {
		if b != 0 {
			return z + bits.LeadingZeros8(b)
		}
		z += 8
	}
	return z
}

// makeWork finds the work for op by caller (our address) now. The search
// starts at a random number: the relay takes each work once, and two asks
// of a minute (two devices woken, a second call) need two.
func makeWork(caller, op string, now time.Time) (int64, uint64) {
	m := now.Unix() / 60
	for n := rand.Uint64(); ; n++ {
		if zeroBits(workHash(caller, op, m, n)) >= workBits {
			return m, n
		}
	}
}
