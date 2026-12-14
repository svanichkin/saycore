package api

import (
	"encoding/json"

	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/network"
	"github.com/svanichkin/saycore/network/relay"
)

// WakePeer is who a wake's push says calls (data: the push's "say"), for a
// phone to show the call with their name and picture from its first ring,
// before the call itself comes (JSON: a Peer; "": the push says none, an
// older caller's or one that knew no key of ours). The note is opened with
// this device's key (keyFile: the node's settings), the caller looked up in
// the running app's contacts, else in the folder dir.
func WakePeer(keyFile, dir, data string) (string, error) {
	own, err := network.PrivateKey(keyFile)
	if err != nil {
		return "", err
	}
	host, err := relay.Open(own, data)
	if err != nil {
		return "", nil
	}
	p := Peer{Host: host}
	if a, err := TheApp(); err == nil {
		var who *contacts.Person
		p.Name, p.Label, who = a.PersonAt(host)
		p.Avatar = AvatarOf(who)
	} else if b, err := contacts.Load(dir); err == nil {
		if who, d := b.ByHost(host); who != nil {
			p.Name, p.Avatar = who.Display(""), AvatarOf(who)
			if d != nil {
				p.Label = d.Label
			}
		}
	}
	out, err := json.Marshal(p)
	return string(out), err
}
