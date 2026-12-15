package contacts

import (
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// An address in Braille is 16 patterns, none of an address with many zero
// bytes a row of blank ones, and reads back as it was.
func TestBraille(t *testing.T) {
	for _, h := range []string{"201:325b:31e1:3135:9918:303a:f9e5:ebb", "300:1::5", "fd00::42", "192.168.1.5"} {
		b := Braille(h)
		if utf8.RuneCountInString(b) != 16 || strings.Count(b, "⠀") > 3 {
			t.Fatalf("%s: %q", h, b)
		}
		back, ok := unbraille(b)
		if !ok || !net.ParseIP(back.Host).Equal(net.ParseIP(h)) || back.Port != DefaultPort || back.Label != "" {
			t.Fatalf("%s: %q back %+v %v", h, b, back, ok)
		}
	}
	if Braille("nothing") != "" {
		t.Fatal("not an address made Braille")
	}
}

// A device's links, the port where not the default and never a label, read
// back as its address; the Braille one also as the system gives it (xn--…).
func TestLinks(t *testing.T) {
	for _, d := range []Device{
		{Host: "201:325b:31e1:3135:9918:303a:f9e5:ebb", Port: DefaultPort},
		{Label: "Mac mini", Host: "201:325b:31e1:3135:9918:303a:f9e5:ebb", Port: 7001},
		{Host: "200::1", Port: 7001},
	} {
		want := Device{Host: d.Host, Port: d.Port}
		for _, link := range []string{d.Link(), d.BrailleLink()} {
			if strings.Contains(link, "@") || strings.Contains(link, "Mac") {
				t.Fatalf("a label in %q", link)
			}
			if got, err := ParseDevice(link); err != nil || got != want {
				t.Fatalf("%q: %+v %v, want %+v", link, got, err, want)
			}
		}
	}
	d := Device{Label: "ноутбук", Host: "201:325b:31e1:3135:9918:303a:f9e5:ebb", Port: 7001}
	if d.Link() != "say://[201:325b:31e1:3135:9918:303a:f9e5:ebb]:7001" {
		t.Fatalf("link %q", d.Link())
	}
	want := Device{Host: d.Host, Port: d.Port}
	link := d.BrailleLink()
	host := strings.TrimPrefix(link, "say://")
	if strings.ContainsAny(host, "@:") {
		t.Fatalf("not all in Braille: %q", link)
	}
	for _, part := range strings.Split(host, ".") {
		if n := utf8.RuneCountInString(part); n == 0 || n > 16 {
			t.Fatalf("a part of %d: %q", n, link)
		}
	}
	ascii, err := idna.Punycode.ToASCII(host)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{link, "say://" + ascii} {
		if got, err := ParseDevice(l); err != nil || got != want {
			t.Fatalf("%q: %+v %v, want %+v", l, got, err, want)
		}
	}
	if b := (Device{Host: "200::1", Port: DefaultPort}).BrailleLink(); utf8.RuneCountInString(b) != len("say://")+16 {
		t.Fatalf("the usual port: 16 patterns, not %q", b)
	}
	// A v0.5.17 link, its label after the port in the Braille: the address
	// and the port read, the label left.
	old := oldBraille(d)
	if got, err := ParseDevice("say://" + old); err != nil || got != want {
		t.Fatalf("an old link %q: %+v %v", old, got, err)
	}
	// label@ is no address, nor are its links.
	for _, s := range []string{"ноутбук@[201::2]:7001", "say://ноутбук@[201::2]:7001"} {
		if _, err := ParseDevice(s); err == nil {
			t.Fatalf("%q read", s)
		}
	}
	if got, err := ParseDevice("[201::2]:7001"); err != nil || got != (Device{Host: "201::2", Port: 7001}) {
		t.Fatalf("%+v %v", got, err)
	}
	// Braille spoiled: not 16 patterns, or not Braille.
	b := []rune(Braille(d.Host))
	for _, s := range []string{string(b[:15]), string(b[:15]) + "x"} {
		if _, err := ParseDevice("say://" + s); err == nil {
			t.Fatalf("%q read", s)
		}
	}
}

// oldBraille is a device's Braille as v0.5.17 wrote it: the address, then the
// port and the label mixed, in parts of 16 between dots.
func oldBraille(d Device) string {
	b := u128Of(net.ParseIP(d.Host).To16()).mul(brailleMix).bytes()
	rest := append(binary.BigEndian.AppendUint16(nil, uint16(d.Port)), d.Label...)
	k := brailleKey(b, len(rest))
	for i := range rest {
		rest[i] ^= k[i]
	}
	b = append(b, rest...)
	var s strings.Builder
	for i, x := range b {
		if i > 0 && i%16 == 0 {
			s.WriteByte('.')
		}
		s.WriteRune(rune(brailleBase + int(x)))
	}
	return s.String()
}
