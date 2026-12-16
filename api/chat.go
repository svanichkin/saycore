package api

import (
	"encoding/json"

	"github.com/svanichkin/saycore/core/chat"
	"github.com/svanichkin/saycore/network/tcp"
)

// The call's chat (core/chat): the conversation with the peer while the
// call lasts, a file's progress among its messages.

// Chat is what a screen hears of the chat: Changed, the conversation is
// not what it was (Messages again); Call, a call's chat begins (true: it
// starts empty) or ends (false).
type Chat interface {
	Changed()
	Call(on bool)
}

// ChatWatch is a screen's watch of the chat (WatchChat), until Stop.
type ChatWatch struct{ stop func() }

// Stop ends the watch.
func (w *ChatWatch) Stop() {
	if w != nil && w.stop != nil {
		w.stop()
		w.stop = nil
	}
}

// Message is an entry of the conversation: Local, ours. It is words (Text),
// a file (File) or a note of the core's own (Note): an app says the last
// two in its own words.
type Message struct {
	Text  string `json:"text,omitempty"`
	Local bool   `json:"local,omitempty"`
	File  *File  `json:"file,omitempty"`
	Note  *Note  `json:"note,omitempty"`
}

// File is a file in the chat, where it is now.
type File struct {
	Name    string  `json:"name"`
	State   string  `json:"state"`             // FileSending and the others
	Done    int64   `json:"done"`              // bytes
	Total   int64   `json:"total"`             // bytes
	Rate    float64 `json:"rate,omitempty"`    // bytes a second now (0: not known yet)
	Seconds float64 `json:"seconds,omitempty"` // sent, received: the whole of it
	Reason  string  `json:"reason,omitempty"`  // failed: why (FileNotRegular, or the system's words)
	AtPeer  bool    `json:"atPeer,omitempty"`  // the reason is the peer's
}

// A file's states (File.State), and the reason of one that cannot be sent.
const (
	FileWaiting     = chat.FileWaiting     // not sent: another is being sent
	FileAsking      = chat.FileAsking      // offered to the peer: its answer awaited (ChatCancelFile)
	FileOffered     = chat.FileOffered     // the peer offers it: ours awaited (ChatAcceptFile, ChatDeclineFile)
	FileDeclined    = chat.FileDeclined    // not taken: by us, or by the peer (AtPeer)
	FileCancelled   = chat.FileCancelled   // stopped while it went: by us, or by the peer (AtPeer)
	FileSending     = chat.FileSending     // going to the peer
	FileConfirming  = chat.FileConfirming  // gone, the peer has not said it is saved
	FileSent        = chat.FileSent        // saved there
	FileUnconfirmed = chat.FileUnconfirmed // gone, the peer never said
	FileReceiving   = chat.FileReceiving   // coming
	FileReceived    = chat.FileReceived    // saved here
	FileInterrupted = chat.FileInterrupted // was coming: the call ended, or another came
	FileFailed      = chat.FileFailed      // not sent (Local) or not received: Reason
	FileNotRegular  = chat.NotRegular
)

// Note is what the core has to tell among the messages: Kind, and its words.
type Note struct {
	Kind string   `json:"kind"`
	Args []string `json:"args,omitempty"`
}

// The notes' kinds (Note.Kind).
const (
	NoteSendFailed   = chat.NoteSendFailed   // a message not sent: the error
	NoteOlderPeer    = chat.NoteOlderPeer    // the peer's Say is from before protocol versions
	NoteUnknownCodec = chat.NoteUnknownCodec // the peer's voice cannot be decoded: its codec
	NoteCodecs       = chat.NoteCodecs       // the two voices' codecs differ: ours, theirs
)

// WatchChat tells c of the conversation's changes and of a call's chat
// beginning and ending, until Stop: every screen showing the chat
// watches it (the window, a phone's views).
func WatchChat(c Chat) *ChatWatch {
	changed, call := chat.Watch(c.Changed), chat.WatchCall(c.Call)
	return &ChatWatch{stop: func() { changed(); call() }}
}

// Messages is the conversation now.
func Messages() []Message {
	ms := chat.Messages()
	out := make([]Message, len(ms))
	for i, m := range ms {
		out[i] = Message{Text: m.Text, Local: m.Local}
		if f := m.File; f != nil {
			out[i].File = &File{Name: f.Name, State: f.State, Done: f.Done, Total: f.Total, Rate: f.Rate, Seconds: f.Took.Seconds(), Reason: f.Reason, AtPeer: f.AtPeer}
		}
		if n := m.Note; n != nil {
			out[i].Note = &Note{Kind: n.Kind, Args: n.Args}
		}
	}
	return out
}

// ChatNote puts a line of the app's own in the conversation, on the peer's
// side, not sent (Not connected).
func ChatNote(text string) { chat.Add(text, false) }

// ChatMessages is the conversation now (JSON: an array of Message).
func ChatMessages() (string, error) {
	b, err := json.Marshal(Messages())
	return string(b), err
}

// ChatSend sends text to the peer, shown as ours; false: no call.
func ChatSend(text string) bool { return chat.SendText(text) }

// ChatSendFile starts sending the file at path (absolute; the app's copy:
// it is read while it goes) to the peer, its progress and its end in the
// chat; false: no call, or a file is being sent.
func ChatSendFile(path string) bool { return chat.SendFile(path) }

// ChatAcceptFile takes the file the peer offers: it comes, saved in the
// downloads (SetDownloads); false: none is offered.
func ChatAcceptFile() bool { return chat.Answer(true) }

// ChatDeclineFile declines the file the peer offers; false: none is.
func ChatDeclineFile() bool { return chat.Answer(false) }

// ChatCancelFile stops the file going: ours (local: offered or being
// sent) or the peer's (being received, or offered: declined), the other
// side told; false: none goes that way.
func ChatCancelFile(local bool) bool {
	if local {
		return chat.CancelSending()
	}
	return chat.CancelReceiving()
}

// SetDownloads is the folder the files received in a call's chat are
// saved in (a phone's: one its Files app shows; "": the user's Downloads).
func SetDownloads(dir string) { tcp.SetDownloads(dir) }

// ChatConnected reports whether there is a peer to write to.
func ChatConnected() bool { return chat.Connected() }
