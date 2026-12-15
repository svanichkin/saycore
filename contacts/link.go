package contacts

import (
	"crypto/sha256"
	"encoding/binary"
	"math/bits"
	"net"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// A device's address given away: a link say://label@[host]:port (the port
// only when it is not the default; no label: no @), or all of it in Braille
// patterns, say://⠜⡏…⢷.⣪⢇…: the address 16 of them, then the port and the
// label (BrailleLink). The label is a name to show only: the address calls.

// brailleBase is the first Braille pattern (⠀): a byte is the pattern of its
// bits.
const brailleBase = 0x2800

// brailleMix spreads the address over all 16 patterns (one with many zero
// bytes is not a row of blank ⠀): its 128 bits multiplied by an odd number,
// modulo 2^128, and back by its inverse.
var brailleMix = u128{0x9E3779B97F4A7C15, 0xF39CC0605CEDC835}

type u128 struct{ hi, lo uint64 }

func (a u128) mul(b u128) u128 {
	hi, lo := bits.Mul64(a.lo, b.lo)
	return u128{hi + a.hi*b.lo + a.lo*b.hi, lo}
}

// inverse of an odd a modulo 2^128 (Newton: each step doubles the bits right).
func (a u128) inverse() u128 {
	x := a
	for range 7 {
		x = x.mul(u128{0, 2}.sub(a.mul(x)))
	}
	return x
}

func (a u128) sub(b u128) u128 {
	lo, borrow := bits.Sub64(a.lo, b.lo, 0)
	hi, _ := bits.Sub64(a.hi, b.hi, borrow)
	return u128{hi, lo}
}

var brailleUnmix = brailleMix.inverse()

func u128Of(b []byte) u128 {
	var v u128
	for i := range 8 {
		v.hi = v.hi<<8 | uint64(b[i])
		v.lo = v.lo<<8 | uint64(b[8+i])
	}
	return v
}

func (a u128) bytes() []byte {
	b := make([]byte, 16)
	for i := range 8 {
		b[i] = byte(a.hi >> (56 - 8*i))
		b[8+i] = byte(a.lo >> (56 - 8*i))
	}
	return b
}

// Braille is host as 16 Braille patterns ("" not an address).
func Braille(host string) string {
	ip := net.ParseIP(host).To16()
	if ip == nil {
		return ""
	}
	var s strings.Builder
	for _, b := range u128Of(ip).mul(brailleMix).bytes() {
		s.WriteRune(rune(brailleBase + int(b)))
	}
	return s.String()
}

// brailleBytes are the bytes Braille patterns are (false: not only
// patterns).
func brailleBytes(s string) ([]byte, bool) {
	b := make([]byte, 0, utf8.RuneCountInString(s))
	for _, r := range s {
		if r < brailleBase || r > brailleBase+0xFF {
			return nil, false
		}
		b = append(b, byte(r-brailleBase))
	}
	return b, true
}

// brailleKey is what the port and the label are mixed with (XOR): a stream
// from the address as written, so that they are no pattern of their own.
func brailleKey(addr []byte, n int) []byte {
	var k []byte
	for i := uint32(0); len(k) < n; i++ {
		h := sha256.Sum256(binary.BigEndian.AppendUint32(append([]byte("say braille "), addr...), i))
		k = append(k, h[:]...)
	}
	return k[:n]
}

// brailleLabelMax is the most of a label's bytes a Braille link keeps (its
// host stays short enough for the system's links).
const brailleLabelMax = 64

// unbraille is the device Braille patterns are (BrailleLink's, the dots
// between their parts left out): the address 16 of them, then the port (2)
// and the label; false: not that.
func unbraille(s string) (Device, bool) {
	b, ok := brailleBytes(strings.ReplaceAll(s, ".", ""))
	if !ok || len(b) != 16 && len(b) < 18 {
		return Device{}, false
	}
	d := Device{Host: net.IP(u128Of(b[:16]).mul(brailleUnmix).bytes()).String(), Port: DefaultPort}
	if len(b) > 16 {
		rest := b[16:]
		k := brailleKey(b[:16], len(rest))
		for i := range rest {
			rest[i] ^= k[i]
		}
		d.Port = int(binary.BigEndian.Uint16(rest))
		if d.Port == 0 || !utf8.Valid(rest[2:]) {
			return Device{}, false
		}
		d.Label = string(rest[2:])
	}
	return d, true
}

// Named is the device's address with its label: label@[host]:port (the port
// only when it is not the default; no label: the address alone).
func (d Device) Named() string { return named(d.Label) + d.user() }

// Link is the device's address as a link: say://label@[host]:port.
func (d Device) Link() string { return "say://" + d.Named() }

// BrailleLink is all of the device in Braille patterns: say://⠜⡏…⢷.⣪⢇…, the
// address 16 of them, then, when there is a label or the port is not the
// default, the port and the label (up to brailleLabelMax bytes), mixed; in
// parts of 16 between dots (a link's host is parts of at most 63 letters as
// the system writes them, xn--…).
func (d Device) BrailleLink() string {
	ip := net.ParseIP(d.Host).To16()
	if ip == nil {
		return ""
	}
	b := u128Of(ip).mul(brailleMix).bytes()
	label := strings.TrimSpace(d.Label)
	for len(label) > brailleLabelMax {
		_, n := utf8.DecodeLastRuneInString(label)
		label = label[:len(label)-n]
	}
	port := d.Port
	if port == 0 {
		port = DefaultPort
	}
	if label != "" || port != DefaultPort {
		rest := append(binary.BigEndian.AppendUint16(nil, uint16(port)), label...)
		k := brailleKey(b, len(rest))
		for i := range rest {
			rest[i] ^= k[i]
		}
		b = append(b, rest...)
	}
	var s strings.Builder
	s.WriteString("say://")
	for i, x := range b {
		if i > 0 && i%16 == 0 {
			s.WriteByte('.')
		}
		s.WriteRune(rune(brailleBase + int(x)))
	}
	return s.String()
}

// named is the label as a link's user, then @: what would end it or break
// the link escaped (a space, @ : / ? # [ ] %), its letters as they are.
func named(label string) string {
	label = strings.TrimSpace(label)
	if label == "" {
		return ""
	}
	var s strings.Builder
	for _, r := range label {
		if r < 0x20 || r == 0x7F || strings.ContainsRune(" @:/?#[]%", r) {
			s.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(r), 16)))
			continue
		}
		s.WriteRune(r)
	}
	return s.String() + "@"
}

// brailleDevice is the device of a link's address part in Braille, or as
// the system may give it (xn--…, a link's host); false: not Braille.
func brailleDevice(s string) (Device, bool) {
	if strings.HasPrefix(strings.ToLower(s), "xn--") {
		if u, err := idna.Punycode.ToUnicode(s); err == nil {
			s = u
		}
	}
	return unbraille(s)
}
