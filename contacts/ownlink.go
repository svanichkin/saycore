package contacts

import (
	"encoding/base64"
	"slices"
	"strings"
)

// What Say keeps on a card for itself, beside the addresses: which of them
// are called in ghost mode, and our card's face (the picture as the app
// makes it for an invitation, bytes the app alone reads). Each is a link of
// its own under its label, say://ghost/200:…/201:… and say://face/<base64>:
// a link is the one field every address book has room for (Contacts takes no
// fields of others) and carries between a person's devices. Neither is an
// address: a Say of before leaves them unread. Neither goes to others: a
// card sent is made anew (myCard), and one received is read without them.
const (
	ghostLink = "say://ghost/"
	faceLink  = "say://face/"
)

// takeOwnLink reads a link of Say's own on the card into p; false: another.
func (p *Person) takeOwnLink(link string) bool {
	link = strings.TrimSpace(link)
	cut := func(prefix string) (string, bool) {
		if len(link) < len(prefix) || !strings.EqualFold(link[:len(prefix)], prefix) {
			return "", false
		}
		return link[len(prefix):], true
	}
	if v, ok := cut(ghostLink); ok {
		for _, host := range strings.Split(v, "/") {
			if host != "" && !slices.Contains(p.ghost, host) {
				p.ghost = append(p.ghost, host)
			}
		}
		return true
	}
	if v, ok := cut(faceLink); ok {
		if b, err := base64.RawURLEncoding.DecodeString(v); err == nil && len(b) > 0 {
			p.face = b
		}
		return true
	}
	return false
}

// links are Say's links on the card: the addresses, each under its label,
// then Say's own.
func (p *Person) links() []osURL {
	var out []osURL
	for _, d := range p.Devices {
		out = append(out, osURL{Label: d.Label, URL: d.Link()})
	}
	var ghosts []string
	for _, d := range p.Devices { // not those gone from the card
		if p.Ghost(d.Host) {
			ghosts = append(ghosts, d.Host)
		}
	}
	if len(ghosts) > 0 {
		out = append(out, osURL{Label: "Say ghost", URL: ghostLink + strings.Join(ghosts, "/")})
	}
	if len(p.face) > 0 {
		out = append(out, osURL{Label: "Say face", URL: faceLink + base64.RawURLEncoding.EncodeToString(p.face)})
	}
	return out
}

// Ghost reports whether calls with the card's device at host are in ghost
// mode.
func (p *Person) Ghost(host string) bool { return slices.Contains(p.ghost, host) }

// SetGhost has calls with the card's device at host in ghost mode, or not.
func (p *Person) SetGhost(host string, on bool) {
	// made anew: the card this one was cloned from has the list too
	ghosts := slices.DeleteFunc(slices.Clone(p.ghost), func(h string) bool { return h == host })
	if on && p.Has(host) {
		ghosts = append(ghosts, host)
	}
	p.ghost = ghosts
}

// Face is the card's face as the app put it there (SetFace; nil: none), not
// to be changed.
func (p *Person) Face() []byte { return p.face }

// SetFace puts the face of the card's picture on it (nil: none), after the
// picture if it is another one (SetPhoto takes off the one before).
func (p *Person) SetFace(face []byte) { p.face = slices.Clone(face) }
