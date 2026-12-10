package api

import (
	"encoding/json"
	"errors"
	"github.com/svanichkin/saycore/contacts"
	"github.com/svanichkin/saycore/logs"
	"github.com/svanichkin/saycore/mediactrl"
	"sync"
	"time"

	"github.com/svanichkin/saycore/core"
	"github.com/svanichkin/saycore/core/callstate"
	"github.com/svanichkin/saycore/core/screen"
	"github.com/svanichkin/saycore/network/tcp"
)

// A call's switches: ours (the microphone, the camera, the call's ghost
// mode) and the peer's as shown here (its sound played, its video shown);
// an app shows them as it likes.
const (
	CallMic    = "mic"
	CallCamera = "camera"
	CallGhost  = "ghost"
	CallHangUp = "hangup" // not a switch: hanging up (HangUp), the key an app may give it
	CallSound  = "sound"
	CallVideo  = "video"
)

// CallSwitchOn reports whether the switch key is on (false for one not a
// switch).
func CallSwitchOn(key string) bool {
	switch key {
	case CallMic:
		return mediactrl.CaptureEnabled()
	case CallCamera:
		return mediactrl.VideoEnabled()
	case CallGhost:
		return tcp.CallGhost()
	case CallSound:
		return mediactrl.PlaybackEnabled()
	case CallVideo:
		return mediactrl.PeerVideoShown()
	}
	return false
}

// TurnCallSwitch turns the switch key over; its state now (false for one
// not a switch). Our camera turned off: our view loses the signal at once.
func TurnCallSwitch(key string) bool {
	var on bool
	switch key {
	case CallMic:
		on = mediactrl.ToggleCapture()
	case CallCamera:
		if on = mediactrl.ToggleVideo(); !on {
			screen.Get().ClearLocal()
		}
	case CallGhost:
		core.ToggleCallGhost()
		on = tcp.CallGhost()
	case CallSound:
		on = mediactrl.TogglePlayback()
	case CallVideo:
		on = mediactrl.TogglePeerVideo()
	default:
		return false
	}
	logs.LogV("[ui] %s on %v", key, on)
	return on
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

// Dial is where a call made is: Step, the peer as shown (Target) and what
// the step has to tell; an app says it in its own words.
type Dial struct {
	Step    string `json:"step"`
	Target  string `json:"target,omitempty"`
	Attempt int    `json:"attempt,omitempty"` // calling: which try it is
	Retry   int    `json:"retry,omitempty"`   // busy, failed: tried again in so many seconds (0: no more)
	Reason  string `json:"reason,omitempty"`  // failed: why, in English
	// incompatible: the two Says' versions ("": not known) and protocols.
	PeerApp   string `json:"peerApp,omitempty"`
	PeerProto int    `json:"peerProto,omitempty"`
	OurApp    string `json:"ourApp,omitempty"`
	OurProto  int    `json:"ourProto,omitempty"`
}

// A call's steps (Dial.Step).
const (
	DialCalling      = "calling"      // a try begins
	DialRinging      = "ringing"      // it rings there
	DialConnected    = "connected"    // answered
	DialLost         = "lost"         // it dropped and is dialled again
	DialBusy         = "busy"         // on another call
	DialFailed       = "failed"       // not reached
	DialIncompatible = "incompatible" // the versions cannot talk
)

var dialSteps = map[core.DialStep]string{
	core.DialCalling: DialCalling, core.DialRingingThere: DialRinging, core.DialConnected: DialConnected, core.DialLost: DialLost,
	core.DialBusy: DialBusy, core.DialFailed: DialFailed, core.DialIncompatible: DialIncompatible,
}

func dialOf(e core.DialEvent) *Dial {
	d := &Dial{Step: dialSteps[e.Step], Target: e.Target, Attempt: e.Attempt, Retry: int(e.Retry.Seconds())}
	if e.Err != nil {
		d.Reason = e.Err.Error()
	}
	var inc *tcp.IncompatibleError
	if errors.As(e.Err, &inc) {
		d.PeerApp, d.PeerProto, d.OurApp, d.OurProto = inc.Peer.App, inc.Peer.Proto, tcp.LocalApp(), tcp.ProtocolVersion
	}
	return d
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
		d = dialOf(*e)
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
	if a, err := TheApp(); err == nil {
		var who *contacts.Person
		p.Name, p.Label, who = a.PersonAt(host)
		p.Avatar = AvatarOf(who)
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
