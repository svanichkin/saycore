package udp

import (
	"math"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/svanichkin/saycore/codec"
	"github.com/svanichkin/saycore/core/callstate"
	"github.com/svanichkin/saycore/device"
	"github.com/svanichkin/saycore/mediactrl"
)

func datagramOf(kind byte, index uint16, payload []byte) []byte {
	h := encodeMediaHeader(kind, index)
	return append(h[:], payload...)
}

// The receiver drops what is not ours or not a datagram of the call, and
// what it cannot read; it ends as its line closes.
func TestReceiverEdges(t *testing.T) {
	pc := listenUDP(t)
	from, stranger := listenUDP(t), listenUDP(t)
	defer from.Close()
	defer stranger.Close()
	var wg sync.WaitGroup
	stop := make(chan struct{})
	var peer *net.UDPAddr
	var mu sync.Mutex
	get := func() *net.UDPAddr { mu.Lock(); defer mu.Unlock(); return peer }
	set := func(a *net.UDPAddr) { mu.Lock(); peer = a; mu.Unlock() }
	startReceiver(&wg, pc, stop, nil, nil, get, set) // no sound, no video taken
	to := pc.LocalAddr()
	send := func(c net.PacketConn, b []byte) {
		if _, err := c.WriteTo(b, to); err != nil {
			t.Fatal(err)
		}
	}
	send(from, datagramOf(mediaKindAudio, 1, []byte{0}))
	for end := time.Now().Add(5 * time.Second); get() == nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the peer not learnt")
		}
	}
	send(stranger, datagramOf(mediaKindAudio, 2, []byte{0})) // not the peer
	send(from, []byte{1})                                    // too short
	send(from, datagramOf(mediaKindVideo, 3, []byte{0xff}))  // no video head
	send(from, datagramOf(mediaKindVideo, 4, appendVideoHead(nil, 1, 0, nil)))
	time.Sleep(100 * time.Millisecond)
	pc.Close() // a read error: the receiver ends
	wg.Wait()
	close(stop)

	// sound to a decoder: a bundle it cannot split
	pc = listenUDP(t)
	audio := make(chan []byte, 1)
	video := make(chan []byte, 1)
	stop = make(chan struct{})
	startReceiver(&wg, pc, stop, audio, video, func() *net.UDPAddr { return nil }, func(*net.UDPAddr) {})
	to = pc.LocalAddr()
	send(from, datagramOf(mediaKindAudio, 5, []byte{0xff, 0xff}))
	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()
	pc.Close()
}

// Full queues: the oldest dropped; with no room at all, the newest.
func TestQueuesFull(t *testing.T) {
	q := make(chan []byte, 1)
	queueVideo(q, []byte{1})
	queueVideo(q, []byte{2})
	if b := <-q; b[0] != 2 {
		t.Fatal("not the newest kept")
	}
	queueVideo(make(chan []byte), []byte{3}) // no room
	a := make(chan []byte, 1)
	queueAudioFrame(a, 1, []byte{1})
	queueAudioFrame(a, 2, []byte{2})
	if b := <-a; b[1] != 2 {
		t.Fatal("not the newest sound kept")
	}
	queueAudioFrame(make(chan []byte), 3, []byte{3})
}

// The decoders' loops: sound muted, too short, ended; video too short,
// after a long gap, unreadable, ended.
func TestDecoderLoops(t *testing.T) {
	var wg sync.WaitGroup
	_, dec, n, _ := initAudioCodec("amrnb")
	stop := make(chan struct{})
	in := make(chan []byte, 4)
	startAudioReceiver(&wg, dec, n, stop, in, device.NewPlaybackQueue(8))
	mediactrl.SetPlaybackEnabled(false)
	in <- []byte{0, 1, 2}
	time.Sleep(20 * time.Millisecond)
	mediactrl.SetPlaybackEnabled(true)
	in <- []byte{0}
	time.Sleep(20 * time.Millisecond)
	close(in)
	wg.Wait()

	vin := make(chan []byte, 4)
	out := make(chan *codec.TextFrame, 1)
	startVideoReceiver(&wg, stop, vin, out, nil)
	vin <- []byte{0, 1}          // too short
	vin <- []byte{0, 1, 0, 9, 9} // unreadable
	time.Sleep(time.Duration(mediaIndexHalf)*mediaTickDuration/4096 + 20*time.Millisecond)
	close(vin)
	wg.Wait()
	close(stop)
}

// Voice riding in a video datagram counts in the voice's rate, not the
// video's: each byte once.
func TestReceiverRidingVoiceRates(t *testing.T) {
	was := useVideo
	useVideo = true
	t.Cleanup(func() { useVideo = was })
	pc, from := listenUDP(t), listenUDP(t)
	defer from.Close()
	var wg sync.WaitGroup
	stop := make(chan struct{})
	startReceiver(&wg, pc, stop, nil, nil, func() *net.UDPAddr { return nil }, func(*net.UDPAddr) {})
	frames := [][]byte{make([]byte, 33), make([]byte, 33)}
	video := make([]byte, 600)
	head := appendVideoHead(nil, 1, 7, frames)
	rode := len(head) - videoSeqBytes - videoFlagsBytes
	if _, err := from.WriteTo(datagramOf(mediaKindVideo, 9, append(head, video...)), pc.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	close(stop)
	pc.Close() // the read ends: the rates published
	wg.Wait()
	_, _, rxA, rxV := callstate.NetRateSnapshot()
	if rxA <= 0 || rxV <= 0 {
		t.Fatalf("rates: voice %.3f, video %.3f kB/s", rxA, rxV)
	}
	got, want := rxA/rxV, float64(rode)/float64(videoSeqBytes+videoFlagsBytes+len(video))
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("voice to video %.4f, want %.4f (%d bytes of voice)", got, want, rode)
	}
}
