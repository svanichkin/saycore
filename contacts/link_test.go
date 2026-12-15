package contacts

import (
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

// A device's links, with its label and its port, read back as the device;
// the Braille one also as the system gives it (xn--…, escaped).
func TestLinks(t *testing.T) {
	for _, d := range []Device{
		{Label: "ноутбук", Host: "201:325b:31e1:3135:9918:303a:f9e5:ebb", Port: DefaultPort},
		{Label: "Mac mini", Host: "201:325b:31e1:3135:9918:303a:f9e5:ebb", Port: 7001},
		{Label: "a@b:c", Host: "200::1", Port: DefaultPort},
		{Host: "200::1", Port: 7001},
	} {
		for _, link := range []string{d.Link(), d.BrailleLink(), d.Named()} {
			got, err := ParseDevice(link)
			if err != nil || got.Label != d.Label || got.Host != d.Host || got.Port != d.Port {
				t.Fatalf("%q: %+v %v, want %+v", link, got, err, d)
			}
		}
		if strings.Contains(d.Link(), " ") || strings.Contains(d.BrailleLink(), " ") {
			t.Fatalf("a space in a link: %q", d.Link())
		}
	}
	d := Device{Label: "ноутбук", Host: "201:325b:31e1:3135:9918:303a:f9e5:ebb", Port: 7001}
	if d.Link() != "say://ноутбук@[201:325b:31e1:3135:9918:303a:f9e5:ebb]:7001" {
		t.Fatalf("link %q", d.Link())
	}
	// The system's: the host in punycode, the user escaped.
	ascii, err := idna.Punycode.ToASCII(Braille(d.Host))
	if err != nil {
		t.Fatal(err)
	}
	sys := "say://%D0%BD%D0%BE%D1%83%D1%82%D0%B1%D1%83%D0%BA@" + ascii + ":7001"
	if got, err := ParseDevice(sys); err != nil || got != d {
		t.Fatalf("%q: %+v %v", sys, got, err)
	}
	// All of it inside the Braille: no @, parts of 16 between dots, the
	// label and the port read back; as the system gives it too (xn--… each).
	for _, d := range []Device{d, {Label: strings.Repeat("ноутбук ", 12), Host: "200::1", Port: DefaultPort}} {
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
		if err != nil || len(ascii) > 253 {
			t.Fatalf("%q: %v, %d letters", ascii, err, len(ascii))
		}
		want := d
		want.Label = strings.TrimSpace(want.Label)
		for len(want.Label) > brailleLabelMax {
			r := []rune(want.Label)
			want.Label = string(r[:len(r)-1])
		}
		for _, l := range []string{link, "say://" + ascii} {
			if got, err := ParseDevice(l); err != nil || got != want {
				t.Fatalf("%q: %+v %v, want %+v", l, got, err, want)
			}
		}
	}
	if b := (Device{Host: "200::1", Port: DefaultPort}).BrailleLink(); utf8.RuneCountInString(b) != len("say://")+16 {
		t.Fatalf("no label, the usual port: 16 patterns, not %q", b)
	}
	// Without a label, as typed before.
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
