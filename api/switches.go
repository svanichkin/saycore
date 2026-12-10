package api

import (
	"github.com/svanichkin/saycore/codec"
	"github.com/svanichkin/saycore/core"
	"github.com/svanichkin/saycore/core/selfview"
	"github.com/svanichkin/saycore/network/tcp"
)

// The network's switches, kept beside the settings: the local network
// (Yggdrasil's discovery of Say nodes in it, which shows them our local
// address) and P2P (direct links through the NATs, which show a peer in a
// call our public address). A call in progress takes them at once; a
// change is told to StartApp's changed.

// NetLAN and NetDirect report the switches as they take effect.
func NetLAN() bool    { return core.LAN() }
func NetDirect() bool { return core.Direct() }

// SetNetLAN and SetNetDirect turn a switch, keep it and apply it.
func SetNetLAN(on bool)    { core.SetLAN(on) }
func SetNetDirect(on bool) { core.SetDirect(on) }

// NetLANForced and NetDirectForced report whether the command line turned
// the switch off (-nolan, -nodirect, -ghost): it stays off whatever is kept.
func NetLANForced() bool    { lan, _ := core.Forced(); return lan }
func NetDirectForced() bool { _, direct := core.Forced(); return direct }

// Our picture outside calls, for a picture taken of us (a card's photo).

// SelfPlain shows our camera as it is (true: ghost mode's cover off) while
// a picture is being taken.
func SelfPlain(on bool) { selfview.SetPlain(on) }

// SelfBare shows our camera as it is, nothing covered (on: shown for its
// shape, as a card's picture is chosen in; off: ghost mode's cover again).
func SelfBare(on bool) { selfview.SetBare(on) }

// SelfTake holds our camera's frame of now (the same one until
// SelfRelease); false: none yet.
func SelfTake() (codec.Frame, bool) { return selfview.Take() }

// SelfTaken reports whether a frame is held (SelfTake).
func SelfTaken() bool { return selfview.Taken() }

// SelfRelease lets the frame held go: the camera's live again.
func SelfRelease() { selfview.Release() }

// Square is a square in a picture: its corner and its side, in pixels.
type Square struct{ X, Y, Side int }

// SelfSquare is the middle square of a w x h frame: what a card's photo
// keeps of it.
func SelfSquare(w, h int) *Square {
	x, y, side := selfview.Square(w, h)
	return &Square{x, y, side}
}

// CallVoice reports whether the call being made is a voice call (the
// cameras off at first), as the core tells the peer; whether it is in
// ghost mode: CallSwitchOn(CallGhost).
func CallVoice() bool { return tcp.CallVoice() }
