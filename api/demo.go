package api

import (
	"time"

	"github.com/svanichkin/saycore/codec"
	"github.com/svanichkin/saycore/core/callstate"
	"github.com/svanichkin/saycore/core/chat"
	"github.com/svanichkin/saycore/core/screen"
)

// A call with no network under it, as for screenshots and tests (Demo is
// the menu's): its chat open with no peer behind it, what is sent going
// nowhere (ChatSend: our lines, ChatNote: the peer's); its figures and a
// file's progress as given.

// DemoCall opens the call's chat with no peer behind it (on), or ends it
// (off: the conversation and the files' progress gone, as a call's end).
func DemoCall(on bool) {
	if on {
		chat.SetActions(func(string) {}, func(string) {})
		return
	}
	chat.SetActions(nil, nil)
}

// keySelf is Address with no node up: the key's (Configure), or Demo's;
// under mu.
var keySelf string

// DemoRemoteFrame gives the peer's view frame f, as a call's video does
// (those watching the peer's frames told).
func DemoRemoteFrame(f *codec.TextFrame) { screen.TellRemote(f) }

// DemoPeer makes the call one with host.
func DemoPeer(host string) { notePeer(host) }

// DemoRates makes the call's figures: sound and video sent and received
// (kB a second) and the time there and back to the peer.
func DemoRates(txAudio, txVideo, rxAudio, rxVideo float64, rtt time.Duration) {
	callstate.UpdateTxAudioRate(txAudio)
	callstate.UpdateTxVideoRate(txVideo)
	callstate.UpdateRxAudioRate(rxAudio)
	callstate.UpdateRxVideoRate(rxVideo)
	callstate.UpdatePeerLatency(rtt)
}

// DemoSending shows the file being sent (ChatSendFile's path) as sent of
// total bytes; DemoReceiving, a file named name coming, received of total.
func DemoSending(path string, sent, total int64) {
	chat.Sending(chat.File{Name: path, State: chat.FileSending, Done: sent, Total: total})
}

func DemoReceiving(name string, received, total int64) {
	chat.Receiving(name, received, total)
}
