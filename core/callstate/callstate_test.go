package callstate

import (
	"testing"
	"time"

	"github.com/svanichkin/saycore/codec"
)

// reset is the state as a process starts with it.
func reset() {
	peerHeard.Store(0)
	netRateMu.Lock()
	peerPath = ""
	netRateMu.Unlock()
	videoLag.Lock()
	videoLag.d, videoLag.set = 0, false
	videoLag.Unlock()
	peerView.Lock()
	peerView.cols, peerView.rows, peerView.none = 0, 0, false
	peerView.Unlock()
	peerMute.Store(false)
}

func TestRates(t *testing.T) {
	reset()
	if !PeerHeardAt().IsZero() {
		t.Fatal("heard before")
	}
	NotePeerHeard()
	if PeerHeardAt().IsZero() {
		t.Fatal("not heard")
	}
	UpdateTxAudioRate(1)
	UpdateTxVideoRate(2)
	UpdateRxAudioRate(3)
	UpdateRxVideoRate(4)
	UpdateTxVideoFPS(25)
	if a, b, c, d := NetRateSnapshot(); a != 1 || b != 2 || c != 3 || d != 4 || TxVideoFPS() != 25 {
		t.Fatal("rates")
	}
	UpdatePeerLatency(time.Second)
	if PeerLatencySnapshot() != time.Second {
		t.Fatal("latency")
	}
	changed := 0
	OnPathChange(func() { changed++ })
	UpdatePeerPath(PathDirect)
	UpdatePeerPath(PathDirect) // the same: not told
	UpdatePeerPath(PathMesh)
	if changed != 2 || PeerPathSnapshot() != PathMesh {
		t.Fatalf("told %d", changed)
	}
	for in, want := range map[float64]float64{-1: 0, 0.5: 0.5, 2: 1} {
		UpdateRxAudioLoss(in)
		UpdateRxVideoLoss(in)
		UpdatePeerVideoLoss(in)
		a, _ := RxAudioLossSnapshot()
		v, _ := RxVideoLossSnapshot()
		p, at := PeerVideoLossSnapshot()
		if a != want || v != want || p != want || at.IsZero() {
			t.Fatalf("%v: %v %v %v", in, a, v, p)
		}
	}
	UpdateVideoLag(400 * time.Millisecond) // the first: as it is
	UpdateVideoLag(0)                      // then a quarter of the way
	if VideoLagSnapshot() != 300*time.Millisecond {
		t.Fatal(VideoLagSnapshot())
	}
	SetRxVideoFPS(10)
	NoteRxVideoFrame()
	if RxVideoFPS() != 10 {
		t.Fatal(RxVideoFPS())
	}
}

func TestPeerView(t *testing.T) {
	reset()
	if _, _, ok, none := PeerView(); ok || none {
		t.Fatal("a view before asked")
	}
	SetPeerView(10, 0) // half a size: nothing
	SetPeerView(-1, 4)
	SetPeerView(10000, 10000)
	if c, r, ok, _ := PeerView(); !ok || c != codec.MaxFrameCols || r != codec.MaxFrameRows {
		t.Fatalf("%dx%d", c, r)
	}
	SetPeerView(0, 0)
	if _, _, ok, none := PeerView(); ok || !none {
		t.Fatal("none asked")
	}
	SetPeerHears(false)
	SetPeerHears(false) // as it is: not said again
	if PeerHears() {
		t.Fatal("muted")
	}
	NewPeer()
	if !PeerHears() {
		t.Fatal("a new peer hears")
	}
}

// Control messages: ours queued (a full queue drops the newest), the
// peer's kept newest first (a full one drops its oldest, or none if the
// reader took one meanwhile).
func TestVideoCtl(t *testing.T) {
	for range cap(videoCtlOut) + 1 {
		SendVideoCtl([]byte{1})
	}
	for len(VideoCtlOut()) > 0 {
		<-VideoCtlOut()
	}
	for i := range cap(videoCtlIn) + 1 {
		NotePeerVideoCtl([]byte{byte(i)})
	}
	if first := <-PeerVideoCtl(); first[0] != 1 {
		t.Fatalf("the oldest kept: %d", first[0])
	}
	NotePeerVideoCtl([]byte{9}) // room again: queued
	was := meanwhile
	defer func() { meanwhile = was }()
	meanwhile = func() { // the reader takes them all meanwhile
		for len(videoCtlIn) > 0 {
			<-videoCtlIn
		}
	}
	NotePeerVideoCtl([]byte{7})
	if got := <-PeerVideoCtl(); got[0] != 7 || len(PeerVideoCtl()) != 0 {
		t.Fatalf("%v", got)
	}
}
