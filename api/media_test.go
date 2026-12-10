package api

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/svanichkin/saycore/codec"
	"github.com/svanichkin/saycore/core"
	"github.com/svanichkin/saycore/core/chat"
	"github.com/svanichkin/saycore/core/screen"
	"github.com/svanichkin/saycore/mediactrl"
)

// The switches turn over and back; a key not a switch does nothing.
func TestCallSwitches(t *testing.T) {
	SetScreen(nil)
	for _, k := range []string{CallMic, CallCamera, CallGhost, CallSound, CallVideo} {
		was := CallSwitchOn(k)
		if TurnCallSwitch(k) == was || CallSwitchOn(k) == was {
			t.Errorf("%s not turned", k)
		}
		if TurnCallSwitch(k) != was {
			t.Errorf("%s not turned back", k)
		}
	}
	if CallSwitchOn(CallHangUp) || TurnCallSwitch(CallHangUp) {
		t.Fatal("hanging up is no switch")
	}
	SetCamera(false)
	SetMicrophone(false)
	if CallSwitchOn(CallCamera) || CallSwitchOn(CallMic) {
		t.Fatal("the phone's switches")
	}
	SetCamera(true)
	SetMicrophone(true)
}

// The views' figures, as data and as JSON; the call's route and lag.
func TestFigures(t *testing.T) {
	ShotRates(25)
	DemoRates(1, 2, 3, 4, 0)
	if f := FiguresOf(false); f.FPS != 25 || f.Audio != 1 || f.Video != 2 {
		t.Fatalf("ours: %+v", f)
	}
	if f := FiguresOf(true); f.FPS != 25 || f.Audio != 3 || f.Video != 4 {
		t.Fatalf("the peer's: %+v", f)
	}
	js, err := CallFigures(true)
	var f Figures
	if err != nil || json.Unmarshal([]byte(js), &f) != nil || f.Audio != 3 {
		t.Fatalf("%s: %v", js, err)
	}
	_ = PeerPath()
	_ = VideoLag()
	OnPingChange(func() {})
	OnPingChange(nil)
}

// Who the call is with, and where the call made is.
func TestCallPeer(t *testing.T) {
	talk.Lock()
	talk.host = ""
	talk.Unlock()
	if js, err := CallPeer(); js != "" || err != nil {
		t.Fatal("a peer before any call")
	}
	DemoPeer("201::1")
	if js, _ := CallPeer(); js != `{"host":"201::1"}` {
		t.Fatal(js)
	}
	dir := configure(t)
	bob(t, dir)
	a, err := StartApp("Mac", nil)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the book read", func() bool { return len(a.Store().Snapshot().People) == 1 })
	if js, _ := CallPeer(); !strings.Contains(js, `"name":"Bob"`) || !strings.Contains(js, `"uid":"BOB"`) {
		t.Fatal(js)
	}
	noteDial(&core.DialEvent{Step: core.DialRingingThere, Target: "201::1"})
	if js, _ := Dialing(); js != `{"step":"ringing","target":"201::1"}` {
		t.Fatal(js)
	}
	noteDial(nil)
}

type chatSeen struct{ changed, calls int }

func (c *chatSeen) Changed()  { c.changed++ }
func (c *chatSeen) Call(bool) { c.calls++ }

// The conversation: lines, files, notes, as data and JSON.
func TestChat(t *testing.T) {
	var none *ChatWatch
	none.Stop()
	var seen chatSeen
	w := WatchChat(&seen)
	DemoCall(true)
	defer DemoCall(false)
	ChatNote("hello")
	if !ChatSend("hi") {
		t.Fatal("not sent")
	}
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = ChatSendFile(file)
	DemoSending(file, 1, 2)
	chat.AddNote(chat.NoteCodecs, "opus", "amrnb")
	ms := Messages()
	var file1, note *Message
	for i := range ms {
		if ms[i].File != nil {
			file1 = &ms[i]
		}
		if ms[i].Note != nil {
			note = &ms[i]
		}
	}
	if file1 == nil || note == nil || note.Note.Kind != NoteCodecs || len(note.Note.Args) != 2 {
		t.Fatalf("%+v", ms)
	}
	if js, err := ChatMessages(); err != nil || !strings.Contains(js, `"hello"`) {
		t.Fatal(js, err)
	}
	SetDownloads(t.TempDir())
	SetDownloads("")
	w.Stop()
	w.Stop() // again: nothing
	if seen.changed == 0 || seen.calls == 0 {
		t.Fatalf("heard %+v", seen)
	}
}

// view is an app's view: what came, and what went.
type view struct {
	frames, selves chan [2]int
	gone           chan bool
}

func newView() *view {
	return &view{make(chan [2]int, 64), make(chan [2]int, 64), make(chan bool, 8)}
}

func (v *view) Frame(w, h int, rgba []byte) { v.frames <- [2]int{w, h} }
func (v *view) Self(w, h int, rgba []byte)  { v.selves <- [2]int{w, h} }
func (v *view) Gone(peer bool)              { v.gone <- peer }

// pixels is a w x h picture in pixels, grey.
func pixels(w, h int) *codec.TextFrame {
	p := &codec.Pixels{W: w, H: h, Y: make([]byte, w*h), Cb: make([]byte, w*h), Cr: make([]byte, w*h)}
	return &codec.TextFrame{Pixels: p}
}

// The call's pictures to an app's view: the peer's as they come (not while
// not shown), ours as sent, and each gone when its frames stop.
func TestVideo(t *testing.T) {
	SetVideo(nil) // none: nothing
	v := newView()
	SetVideo(v)
	defer SetVideo(nil)
	screen.TellRemote(pixels(4, 2))
	if got := <-v.frames; got != [2]int{4, 2} {
		t.Fatal(got)
	}
	for _, tf := range []*codec.TextFrame{nil, {}, {Pixels: &codec.Pixels{W: 4, H: 2}}} {
		screen.TellRemote(tf) // no picture: nothing
	}
	mediactrl.TogglePeerVideo()
	screen.TellRemote(pixels(4, 2)) // not shown: nothing
	mediactrl.TogglePeerVideo()
	callSelf(codec.Frame{Data: make([]byte, 3*3*2), Width: 3, Height: 2})
	if got := <-v.selves; got != [2]int{3, 2} {
		t.Fatal(got)
	}
	callSelf(codec.Frame{Width: 3, Height: 2}) // no pixels: nothing
	select {
	case peer := <-v.gone:
		_ = peer
	case <-time.After(screen.FreezeAfter * 3):
		t.Fatal("the frames' end not told")
	}
	SetVideo(newView()) // another: the first stopped
}

// rec is an app's Frames.
type rec chan [2]int

func (r rec) Frame(w, h int, _ []byte) { r <- [2]int{w, h} }

// A camera that is a file: our picture outside calls (ghost mode's
// Appearance), and as an app watches it.
func TestOwnVideo(t *testing.T) {
	dir := t.TempDir()
	clip := filepath.Join(dir, "clip.y4m")
	const w, h = 32, 16
	data := []byte(fmt.Sprintf("YUV4MPEG2 W%d H%d F30:1 Ip A1:1 C420jpeg\n", w, h))
	for range 3 {
		data = append(data, "FRAME\n"...)
		data = append(data, make([]byte, w*h*3/2)...)
	}
	if err := os.WriteFile(clip, data, 0o644); err != nil {
		t.Fatal(err)
	}
	SetCameraFile(clip)
	defer SetCameraFile("")

	r := make(rec, 64)
	own := WatchOwn(r)
	if got := <-r; got != [2]int{w, h} {
		t.Fatal(got)
	}
	own.Stop()
	own.Stop()
	(&Watching{}).Stop()
	var nobody *Watching
	nobody.Stop()
	WatchOwn(nil).Stop()
	WatchOther(nil).Stop()
	other := WatchOther(rec(make(chan [2]int, 8)))
	other.Stop()

	shown := make(chan *codec.TextFrame, 8)
	var slotOn atomic.Bool
	offAsked := make(chan struct{}, 1)
	stop := WatchLook(func() (int, int, bool) {
		if !slotOn.Load() {
			select {
			case offAsked <- struct{}{}:
			default:
			}
		}
		return 16, 8, slotOn.Load()
	}, func(tf *codec.TextFrame) { shown <- tf })
	<-offAsked // a frame came while the pane was not shown: nothing made
	slotOn.Store(true)
	if tf := <-shown; tf == nil {
		t.Fatal("no picture")
	}
	stop()
	// A terminal's screen (cells): a pane of no size makes no picture.
	SetScreen(cells{})
	defer SetScreen(nil)
	said := make(logged, 64)
	SetLogger(said)
	defer SetLogger(nil)
	bad := WatchLook(func() (int, int, bool) { return 0, 0, true }, func(*codec.TextFrame) { t.Error("a picture of no size") })
	for line := range said {
		if strings.Contains(line, "the settings' picture") {
			break
		}
	}
	bad()
}

// cells is a terminal's screen: cells, not pixels.
type cells struct{ phone }

func (cells) Pixels() bool { return false }

func TestNoise(t *testing.T) {
	if p := NoisePixels(8, 4); p == nil || p.W != 8 {
		t.Fatal("no snow")
	}
	if n := Noise(8, 4); len(n) != 8*4*4 {
		t.Fatal(len(n))
	}
	if Noise(0, 0) != nil {
		t.Fatal("snow of no size")
	}
}

// logged is a Logger whose lines come to a channel.
type logged chan string

func (l logged) Log(line string) {
	select {
	case l <- line:
	default:
	}
}
