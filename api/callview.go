package api

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/svanichkin/saycore/core"
	"github.com/svanichkin/saycore/core/callmenu"
	"github.com/svanichkin/saycore/core/callstate"
	"github.com/svanichkin/saycore/core/menu"
	"github.com/svanichkin/saycore/core/screen"
)

// A call's views: their menus (core/callmenu): a tap on our view opens ours (the
// microphone, the camera, ghost mode, hanging up: x), a tap on the peer's
// opens its (its sound, its video). The app draws them as it likes.

// The call menus' keys (CallMenuDo, CallSwitchOn).
const (
	CallMic    = callmenu.Mic
	CallCamera = callmenu.Camera
	CallGhost  = callmenu.Ghost
	CallHangUp = callmenu.HangUp
	CallSound  = callmenu.Sound
	CallVideo  = callmenu.Video
)

func callMenu(peer bool) []menu.Item {
	if peer {
		return callmenu.Peer()
	}
	return callmenu.Self()
}

// CallMenu is our view's menu (peer false) or the peer view's (JSON: an
// array of Item, each switch's mark ✓ or x in its colour; x: hanging up).
func CallMenu(peer bool) (string, error) {
	col := callMenu(peer)
	b, err := json.Marshal(itemsOf(col))
	return string(b), err
}

// CallSwitchOn reports whether the switch key of a view's menu is on.
func CallSwitchOn(key string) bool { return callmenu.On(key) }

// CallMenuDo does the item key of either view's menu; CallMenu then tells
// what it changed.
func CallMenuDo(key string) error {
	if !callmenu.Do(key) {
		return fmt.Errorf("say: no %q in the call's menus", key)
	}
	return nil
}

// Figures are what a view's media runs at now, under the view or wherever
// an app shows them: the frames a second (ours, those sent to the peer: an
// unchanged frame sends nothing; the peer's, those given to the screens),
// the sound's and the video's rates in kilobytes a second, and whether
// each is on (our microphone and camera, the peer's sound and video here).
type Figures struct {
	FPS     int     `json:"fps"`
	Audio   float64 `json:"audio"`
	Video   float64 `json:"video"`
	AudioOn bool    `json:"audioOn"`
	VideoOn bool    `json:"videoOn"`
}

// FiguresOf are our view's figures now (peer false) or the peer view's.
func FiguresOf(peer bool) Figures {
	txA, txV, rxA, rxV := callstate.NetRateSnapshot()
	if peer {
		return Figures{FPS: callstate.RxVideoFPS(), Audio: rxA, Video: rxV, AudioOn: CallSwitchOn(CallSound), VideoOn: CallSwitchOn(CallVideo)}
	}
	return Figures{FPS: callstate.TxVideoFPS(), Audio: txA, Video: txV, AudioOn: CallSwitchOn(CallMic), VideoOn: CallSwitchOn(CallCamera)}
}

// CallFigures is FiguresOf as JSON (an app's not in Go).
func CallFigures(peer bool) (string, error) {
	b, err := json.Marshal(FiguresOf(peer))
	return string(b), err
}

// PeerPath is the route the call takes now ("P2P": straight to the peer;
// "" not known).
func PeerPath() string { return callstate.PeerPathSnapshot() }

// PeerLatencyMs is PeerLatency in milliseconds (an app's not in Go).
func PeerLatencyMs() int { return int(PeerLatency().Milliseconds()) }

// PeerLatency is the time there and back to the peer now (0: not known).
func PeerLatency() time.Duration { return callstate.PeerLatencySnapshot() }

// VideoLag is how far the peer's video runs behind now (0: not known).
func VideoLag() time.Duration { return callstate.VideoLagSnapshot() }

// OnPingChange tells f when the route the call takes changes (a screen
// draws the ping anew); one f at a time.
func OnPingChange(f func()) { callstate.OnPathChange(f) }

// ShotRates makes the call's figures n frames a second, ours sent and the
// peer's shown, as a picture made for a shot has them.
func ShotRates(n int) {
	callstate.UpdateTxVideoFPS(n)
	callstate.SetRxVideoFPS(n)
}

// Peer is who a call is with (being dialled, ringing or talking): their
// name and picture from the address book ("", nil: not there), the
// device's label and its address.
type Peer struct {
	Name   string  `json:"name,omitempty"`
	Label  string  `json:"label,omitempty"`
	Host   string  `json:"host"`
	Avatar *Avatar `json:"avatar,omitempty"`
}

// Dial is where a call made is (core.DialParts): Head what happens
// (Dialing, Line busy), Target the peer as shown, Detail the step's own.
type Dial struct {
	Head   string `json:"head"`
	Target string `json:"target,omitempty"`
	Detail string `json:"detail,omitempty"`
}

var talk struct {
	sync.Mutex
	host string
	dial *Dial // the call being dialled's last step (nil: none)
}

// notePeer: the call is with host.
func notePeer(host string) {
	talk.Lock()
	talk.host = host
	talk.Unlock()
	screen.Get().Redraw() // what is drawn of the peer is another's
}

// PeerHost is the address of who the call is with (being dialled, ringing,
// talking, or the last there was; "" before any).
func PeerHost() string {
	talk.Lock()
	defer talk.Unlock()
	return talk.host
}

// noteDial: the call being dialled is at e (nil: dialled no more).
func noteDial(e *core.DialEvent) {
	var d *Dial
	if e != nil {
		head, target, detail := core.DialParts(*e)
		d = &Dial{Head: head, Target: target, Detail: detail}
	}
	talk.Lock()
	talk.dial = d
	talk.Unlock()
}

// CallPeer is who the call is with (JSON: a Peer; "" before any call).
func CallPeer() (string, error) {
	host := PeerHost()
	if host == "" {
		return "", nil
	}
	p := Peer{Host: host}
	menuMu.Lock()
	a := menuApp
	menuMu.Unlock()
	if a != nil {
		var av *menu.Avatar
		p.Name, p.Label, av = a.PersonAt(host)
		if av != nil {
			p.Avatar = &Avatar{UID: av.UID, Tag: av.Tag, Initials: av.Initials}
		}
	}
	b, err := json.Marshal(p)
	return string(b), err
}

// Dialing is where the call being dialled is (JSON: a Dial; "": none).
func Dialing() (string, error) {
	talk.Lock()
	d := talk.dial
	talk.Unlock()
	if d == nil {
		return "", nil
	}
	b, err := json.Marshal(d)
	return string(b), err
}
