// Package chat is a call's chat: the conversation (what was written either
// way, and the files' entries, updated in place while they go), the call's
// handlers that send to the peer, and the progress of a file sent or
// received. The network writes here; a screen draws Messages and is told
// of changes (Watch) and of a call's chat beginning and ending (OnCall).
// No screen is imported here.
package chat

import (
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Message is one entry of the conversation: Local, ours. It is words
// (Text), a file (File) or a note of the core's own (Note): a screen says
// the last two in its own words.
type Message struct {
	Text  string
	Local bool
	File  *File // never changed in place: an update is another File
	Note  *Note
}

// File is a file in the chat, where it is now.
type File struct {
	Name        string
	State       string        // FileSending and the others
	Done, Total int64         // bytes
	Rate        float64       // bytes a second now (0: not known yet)
	Took        time.Duration // sent, received: the whole of it
	Reason      string        // failed: why (NotRegular, or the system's words)
	AtPeer      bool          // the reason is the peer's
}

// A file's states.
const (
	FileWaiting     = "waiting"     // not sent: another is being sent
	FileAsking      = "asking"      // offered to the peer: its answer awaited (CancelSending)
	FileOffered     = "offered"     // the peer offers it: our answer awaited (Answer, CancelReceiving)
	FileDeclined    = "declined"    // not taken: by us, or by the peer (AtPeer)
	FileCancelled   = "cancelled"   // stopped while it went: by us, or by the peer (AtPeer)
	FileSending     = "sending"     // going to the peer
	FileConfirming  = "confirming"  // gone, the peer has not said it is saved
	FileSent        = "sent"        // saved there
	FileUnconfirmed = "unconfirmed" // gone, the peer never said
	FileReceiving   = "receiving"   // coming
	FileReceived    = "received"    // saved here
	FileInterrupted = "interrupted" // was coming: the call ended, or another came
	FileFailed      = "failed"      // not sent (Local) or not received: Reason
)

// NotRegular is the Reason of a file that is not a regular one.
const NotRegular = "not a regular file"

// Note is what the core has to tell among the messages: Kind, and its
// words (an error's, the codecs' names).
type Note struct {
	Kind string
	Args []string
}

// The notes' kinds.
const (
	NoteSendFailed   = "sendFailed"   // a message not sent: the error
	NoteOlderPeer    = "olderPeer"    // the peer's Say is from before protocol versions
	NoteUnknownCodec = "unknownCodec" // the peer's voice cannot be decoded: its codec
	NoteCodecs       = "codecs"       // the two voices' codecs differ: ours, theirs
)

// AddNote puts a note in the conversation, on the peer's side.
func AddNote(kind string, args ...string) {
	state.Lock()
	appendLocked(Message{Note: &Note{Kind: kind, Args: args}})
	state.Unlock()
	changed()
}

var state chatState

type chatState struct {
	sync.RWMutex
	messages []Message
	// A file being sent and one being received each show their progress
	// in a chat entry that is updated in place (see liveEntry).
	sending   liveEntry
	receiving liveEntry
	onText    func(string)
	onFile    func(string)
	// A file's answers (SetFileActions): ours to the one offered, and the
	// one going either way stopped.
	onAnswer    func(accept bool)
	onCancelOut func()
	onCancelIn  func()
}

// liveEntry is a chat entry updated in place: a file transfer's progress,
// replaced by its result when it ends.
type liveEntry struct {
	active bool
	idx    int // 1-based index into state.messages; 0: not shown yet
	rate   transferRate
}

var (
	watchMu      sync.Mutex
	watchers     = map[*func()]struct{}{}
	callWatchers = map[*func(bool)]struct{}{}
)

// Watch tells f, until stop, when the conversation changed (a screen draws
// it anew): each screen showing it watches it.
func Watch(f func()) (stop func()) {
	p := &f
	watchMu.Lock()
	watchers[p] = struct{}{}
	watchMu.Unlock()
	return func() {
		watchMu.Lock()
		delete(watchers, p)
		watchMu.Unlock()
	}
}

// WatchCall tells f, until stop, when a call's chat begins (true) or ends
// (false): each screen showing the chat watches it.
func WatchCall(f func(on bool)) (stop func()) {
	p := &f
	watchMu.Lock()
	callWatchers[p] = struct{}{}
	watchMu.Unlock()
	return func() {
		watchMu.Lock()
		delete(callWatchers, p)
		watchMu.Unlock()
	}
}

func changed() {
	watchMu.Lock()
	fs := make([]func(), 0, len(watchers))
	for p := range watchers {
		fs = append(fs, *p)
	}
	watchMu.Unlock()
	for _, f := range fs {
		f()
	}
}

// SetActions installs the call's handlers: a message and a file to the
// peer (nil, nil: the call is over). A call's chat begins empty and is
// gone as the call ends: nothing of it is kept.
func SetActions(onText, onFile func(string)) {
	state.Lock()
	// Nothing of a conversation is kept: it begins empty with its call and
	// goes as the call ends (in memory only, never on disk).
	if (onText != nil) != (state.onText != nil) {
		state.messages = nil
	}
	state.onText, state.onFile = onText, onFile
	if onText == nil {
		state.sending = liveEntry{}
		state.receiving = liveEntry{}
		state.onAnswer, state.onCancelOut, state.onCancelIn = nil, nil, nil
	}
	state.Unlock()
	watchMu.Lock()
	fs := make([]func(bool), 0, len(callWatchers))
	for p := range callWatchers {
		fs = append(fs, *p)
	}
	watchMu.Unlock()
	for _, f := range fs {
		f(onText != nil)
	}
	changed()
}

// SetFileActions installs the call's answers to a file: ours to the one
// the peer offers (accept or decline), and stopping the one we send or
// the one we receive. SetActions(nil, nil) takes them away.
func SetFileActions(answer func(accept bool), cancelOut, cancelIn func()) {
	state.Lock()
	state.onAnswer, state.onCancelOut, state.onCancelIn = answer, cancelOut, cancelIn
	state.Unlock()
}

// Answer takes (accept) or declines the file the peer offers; false: none
// is offered.
func Answer(accept bool) bool {
	state.RLock()
	f, offered := state.onAnswer, state.receiving.active && state.liveStateLocked(&state.receiving) == FileOffered
	state.RUnlock()
	if f == nil || !offered {
		return false
	}
	go f(accept)
	return true
}

// CancelSending stops the file we offer or send; false: none goes.
func CancelSending() bool {
	state.RLock()
	f, on := state.onCancelOut, state.sending.active
	state.RUnlock()
	if f == nil || !on {
		return false
	}
	go f()
	return true
}

// CancelReceiving stops the file coming (one offered: declined); false:
// none comes.
func CancelReceiving() bool {
	state.RLock()
	f, on := state.onCancelIn, state.receiving.active
	state.RUnlock()
	if f == nil || !on {
		return false
	}
	go f()
	return true
}

// liveStateLocked is the state e's entry shows ("": none yet).
func (s *chatState) liveStateLocked(e *liveEntry) string {
	if e.idx > 0 && e.idx <= len(s.messages) && s.messages[e.idx-1].File != nil {
		return s.messages[e.idx-1].File.State
	}
	return ""
}

// Offered shows the file the peer offers, our answer awaited.
func Offered(name string, total int64) {
	state.Lock()
	state.receiving = liveEntry{active: true}
	setLiveLocked(&state.receiving, false, File{Name: name, State: FileOffered, Total: total})
	state.Unlock()
	changed()
}

// Connected reports whether a call's peer can receive chat messages.
func Connected() bool {
	state.RLock()
	defer state.RUnlock()
	return state.onText != nil
}

// Add appends a message to the conversation.
func Add(text string, local bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	state.Lock()
	appendLocked(Message{Text: text, Local: local})
	state.Unlock()
	changed()
}

// SendText sends text to the peer and shows it as ours; false: no call (it
// is not sent).
func SendText(text string) bool {
	state.RLock()
	onText := state.onText
	state.RUnlock()
	if onText == nil {
		return false
	}
	go onText(text)
	Add(text, true)
	return true
}

// SendFile starts sending the file at path (absolute) to the peer; false:
// no call, or a file is being sent (one at a time: noted in the chat).
func SendFile(path string) bool {
	state.Lock()
	onFile := state.onFile
	if onFile == nil {
		state.Unlock()
		return false
	}
	if state.sending.active {
		appendLocked(Message{Local: true, File: &File{Name: filepath.Base(path), State: FileWaiting}})
		state.Unlock()
		changed()
		return false
	}
	state.sending = liveEntry{active: true}
	state.Unlock()
	go onFile(path)
	changed()
	return true
}

// Messages is the conversation now (a copy).
func Messages() []Message {
	state.RLock()
	defer state.RUnlock()
	return append([]Message(nil), state.messages...)
}

// historyLimit is how many chat entries are kept.
const historyLimit = 500

// appendLocked adds an entry, dropping the oldest beyond the limit (and
// keeping the live entries pointing at theirs).
func appendLocked(m Message) {
	state.messages = append(state.messages, m)
	if drop := len(state.messages) - historyLimit; drop > 0 {
		state.messages = append([]Message(nil), state.messages[drop:]...)
		for _, e := range []*liveEntry{&state.sending, &state.receiving} {
			e.idx = max(0, e.idx-drop)
		}
	}
}

// setLiveLocked shows f in e's chat entry, adding the entry if needed.
func setLiveLocked(e *liveEntry, local bool, f File) {
	f.Name = filepath.Base(f.Name)
	if e.idx > 0 && e.idx <= len(state.messages) {
		state.messages[e.idx-1].File = &f
		return
	}
	appendLocked(Message{Local: local, File: &f})
	e.idx = len(state.messages)
}

// Sending shows the file being sent in its chat entry on our side:
// FileSending, or FileConfirming once it is all gone.
func Sending(f File) {
	state.Lock()
	if f.State == FileSending {
		f.Rate = state.sending.rate.observe(f.Done, time.Now())
	}
	setLiveLocked(&state.sending, true, f)
	state.Unlock()
	changed()
}

// FinishSending replaces the sent file's entry with how it ended; another
// file can be sent after it.
func FinishSending(f File) {
	state.Lock()
	setLiveLocked(&state.sending, true, f)
	state.sending = liveEntry{}
	state.Unlock()
	changed()
}

// Receiving shows how far an incoming file is in its chat entry, on the
// peer's side; FinishReceiving replaces it with how it ended.
func Receiving(name string, received, total int64) {
	state.Lock()
	state.receiving.active = true
	setLiveLocked(&state.receiving, false, File{Name: name, State: FileReceiving, Done: received, Total: total,
		Rate: state.receiving.rate.observe(received, time.Now())})
	state.Unlock()
	changed()
}

// FinishReceiving replaces the incoming file's entry with how it ended, or
// adds it as a new entry if there is none.
func FinishReceiving(f File) {
	state.Lock()
	setLiveLocked(&state.receiving, false, f)
	state.receiving = liveEntry{}
	state.Unlock()
	changed()
}
