package contacts

import (
	"math/bits"
	"net"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// A device's address given away: a link say://label@[host]:port, or the same
// with the address as 16 Braille patterns, say://label@⠜⡏…⢷:port (the port
// only when it is not the default; no label: no @). The label is a name to
// show only: the address calls.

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

// unbraille is the address 16 Braille patterns are (false: not that).
func unbraille(s string) (string, bool) {
	if utf8.RuneCountInString(s) != 16 {
		return "", false
	}
	b := make([]byte, 0, 16)
	for _, r := range s {
		if r < brailleBase || r > brailleBase+0xFF {
			return "", false
		}
		b = append(b, byte(r-brailleBase))
	}
	return net.IP(u128Of(b).mul(brailleUnmix).bytes()).String(), true
}

// Named is the device's address with its label: label@[host]:port (the port
// only when it is not the default; no label: the address alone).
func (d Device) Named() string { return named(d.Label) + d.user() }

// Link is the device's address as a link: say://label@[host]:port.
func (d Device) Link() string { return "say://" + d.Named() }

// BrailleLink is the device's address as a link, the address in Braille:
// say://label@⠜⡏…⢷:port.
func (d Device) BrailleLink() string {
	s := "say://" + named(d.Label) + Braille(d.Host)
	if d.Port != DefaultPort && d.Port != 0 {
		s += ":" + strconv.Itoa(d.Port)
	}
	return s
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

// hostOf is the host of a link's address part: the address, or its Braille
// patterns, or those as the system may give them (xn--…, a link's host).
func hostOf(s string) string {
	if strings.HasPrefix(strings.ToLower(s), "xn--") {
		if u, err := idna.Punycode.ToUnicode(s); err == nil {
			s = u
		}
	}
	if h, ok := unbraille(s); ok {
		return h
	}
	return s
}
