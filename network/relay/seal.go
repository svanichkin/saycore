package relay

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"strings"

	"filippo.io/edwards25519"
	"golang.org/x/crypto/nacl/box"
)

// A wake's note: who calls (the caller's address), sealed for the phone's
// key alone (its Yggdrasil key, as a Curve25519 one): the relay, Apple and
// Google carry it unread; the phone shows the call with the caller's name
// and picture from the first ring, before the call itself comes.
const sealed = "s1."

// Seal seals note for the node with key to (Wake's data).
func Seal(to ed25519.PublicKey, note string) (string, error) {
	p, err := new(edwards25519.Point).SetBytes(to)
	if err != nil {
		return "", err
	}
	var pub [32]byte
	copy(pub[:], p.BytesMontgomery())
	b, err := box.SealAnonymous(nil, []byte(note), &pub, rand.Reader)
	if err != nil {
		return "", err
	}
	return sealed + base64.RawURLEncoding.EncodeToString(b), nil
}

// Open is the note sealed for own (Seal's); a wake with none (a random
// number, an older caller's) or not ours: an error.
func Open(own ed25519.PrivateKey, data string) (string, error) {
	rest, ok := strings.CutPrefix(data, sealed)
	if !ok {
		return "", errors.New("relay: no note")
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil {
		return "", err
	}
	p, err := new(edwards25519.Point).SetBytes(own.Public().(ed25519.PublicKey))
	if err != nil {
		return "", err
	}
	var pub, priv [32]byte
	copy(pub[:], p.BytesMontgomery())
	h := sha512.Sum512(own.Seed()) // the key's scalar, as Ed25519 makes it (X25519 clamps it)
	copy(priv[:], h[:32])
	note, ok := box.OpenAnonymous(nil, b, &pub, &priv)
	if !ok {
		return "", errors.New("relay: the note is not ours")
	}
	return string(note), nil
}
