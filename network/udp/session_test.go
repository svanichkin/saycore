package udp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/svanichkin/saycore/codec"
	"github.com/svanichkin/saycore/core/callstate"
	"github.com/svanichkin/saycore/core/screen"
	"github.com/svanichkin/saycore/device"
	"github.com/svanichkin/saycore/mediactrl"
)

// testScreen counts the frames a call shows.
type testScreen struct {
	pixels        bool
	local, remote atomic.Int32
	cols, rows    int
}

func (s *testScreen) Pixels() bool                    { return s.pixels }
func (s *testScreen) Mono() bool                      { return false }
func (s *testScreen) SelfSlot() (int, int, bool)      { return 20, 10, true }
func (s *testScreen) View() (int, int, bool)          { return s.cols, s.rows, true }
func (s *testScreen) SetLocal(*codec.TextFrame) bool  { s.local.Add(1); return true }
func (s *testScreen) SetRemote(*codec.TextFrame) bool { s.remote.Add(1); return true }
func (s *testScreen) ClearFrames()                    {}
func (s *testScreen) ClearLocal()                     {}
func (s *testScreen) Redraw()                         {}
func (s *testScreen) Start(context.Context)           {}

// fakeDevices: no speaker, a microphone of a tone, a camera of a moving
// picture (a file of frames): nothing of the machine's is opened.
func fakeDevices(t *testing.T) {
	t.Helper()
	sp, mic, sv := startSpeaker, startMic, startSystemVoice
	t.Cleanup(func() { startSpeaker, startMic, startSystemVoice = sp, mic, sv })
	startSpeaker = func(int, int, int, int, int, *device.PlaybackQueue, <-chan struct{}, func([]int16), func()) (*device.Speaker, error) {
		return &device.Speaker{}, nil // opens nothing, its clock never runs
	}
	startMic = func(ctx context.Context, rate, _ int) (<-chan device.AudioCaptureFrame, error) {
		out := make(chan device.AudioCaptureFrame, 8)
		go func() {
			defer close(out)
			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			var n uint64
			for {
				select {
				case <-ctx.Done():
					return
				case now := <-tick.C:
					s := make([]int16, rate/50)
					for i := range s {
						s[i] = int16(8000 * math.Sin(2*math.Pi*300*float64(n+uint64(i))/float64(rate)))
					}
					select {
					case out <- device.AudioCaptureFrame{Samples: s, CapturedAt: now, FirstSample: n}:
					case <-ctx.Done():
						return
					}
					n += uint64(len(s))
				}
			}
		}()
		return out, nil
	}
	var y4m bytes.Buffer
	w, h := 160, 120
	fmt.Fprintf(&y4m, "YUV4MPEG2 W%d H%d F30:1 C444\n", w, h)
	rng := rand.New(rand.NewSource(1))
	for f := range 90 {
		y4m.WriteString("FRAME\n")
		frame := make([]byte, 3*w*h)
		for i := 0; i < w*h; i++ {
			x, y := i%w, i/w
			frame[i] = byte(40 + (x*2+y+f*3)%180 + rng.Intn(8))
			frame[w*h+i] = byte(100 + x%40)
			frame[2*w*h+i] = byte(110 + y%30)
		}
		y4m.Write(frame)
	}
	path := filepath.Join(t.TempDir(), "cam.y4m")
	if err := os.WriteFile(path, y4m.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	device.SetCameraFile(path)
	t.Cleanup(func() { device.SetCameraFile("") })
}

func listenUDP(t *testing.T) net.PacketConn {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return pc
}

// A call's media between two sessions on this machine: voice both ways,
// video both ways (Say's cells and the smooth coder), shown on each side.
func TestSessions(t *testing.T) {
	fakeDevices(t)
	Configure(true, true)
	t.Cleanup(func() { Configure(true, false) })
	mediactrl.SetVideoEnabled(true)
	for _, c := range []struct {
		coder  string
		pixels bool
	}{{"say", false}, {"smooth", true}, {"smooth", false}, {"say", true}} {
		coder := c.coder
		t.Run(fmt.Sprint(coder, c.pixels), func(t *testing.T) {
			if err := SetVideoCodec(coder, 0, 0); err != nil {
				t.Fatal(err)
			}
			defer SetVideoCodec("smooth", 0, 0)
			sc := &testScreen{cols: 40, rows: 15, pixels: c.pixels}
			screen.Set(sc)
			defer screen.Set(nil)
			callstate.SetPeerView(40, 15) // the peer's size told: no wait
			pa, pb := listenUDP(t), listenUDP(t)
			a, err := StartSession(pa, pb.LocalAddr().(*net.UDPAddr), "", 30, false)
			if err != nil {
				t.Fatal(err)
			}
			b, err := StartSession(pb, nil, "amrnb", 30, false)
			if err != nil {
				t.Fatal(err)
			}
			for end := time.Now().Add(15 * time.Second); sc.remote.Load() < 4 || sc.local.Load() < 2; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("frames shown: %d of the peer, %d ours", sc.remote.Load(), sc.local.Load())
				}
			}
			a.Stop()
			b.Stop()
			<-a.Done()
			<-b.Done()
			pa.Close()
			pb.Close()
		})
	}
}

func TestSessionFailures(t *testing.T) {
	fakeDevices(t)
	Configure(true, false)
	pc := listenUDP(t)
	defer pc.Close()
	s, err := StartSession(pc, nil, "nonesuch", 30, false)
	if err != nil {
		t.Fatal("a codec of none: the call still goes:", err)
	}
	s.Stop()
	startSpeaker = func(int, int, int, int, int, *device.PlaybackQueue, <-chan struct{}, func([]int16), func()) (*device.Speaker, error) {
		return nil, errors.New("no speaker")
	}
	s, err = StartSession(pc, nil, "", 30, false)
	if err != nil {
		t.Fatal("no speaker: the call still goes, the voice not played:", err)
	}
	s.Stop()
}

// The same through bad paths: losses, a narrow link; each side's media
// through its own; the cells sent grey (a mono peer).
func TestSessionsBadPath(t *testing.T) {
	fakeDevices(t)
	Configure(true, true)
	t.Cleanup(func() { Configure(true, false); SetNetSim("") })
	mediactrl.SetVideoEnabled(true)
	if SetNetSim("nonesuch") == nil || len(NetSimNames()) != len(netSimScenarios) {
		t.Fatal("the scenarios")
	}
	for _, c := range []struct {
		coder, sim string
		mono       bool
	}{{"say", "heavy", true}, {"smooth", "loss", false}, {"smooth", "narrow", false}} {
		t.Run(c.coder+"-"+c.sim, func(t *testing.T) {
			SetVideoCodec(c.coder, 0, 0)
			defer SetVideoCodec("smooth", 0, 0)
			if err := SetNetSim(c.sim); err != nil {
				t.Fatal(err)
			}
			// the control connection between them: what a receiver asks
			// goes to the sender (one process: both share it)
			var bridged atomic.Int32
			bridge, unbridge := context.WithCancel(context.Background())
			defer unbridge()
			go func() {
				for {
					select {
					case <-bridge.Done():
						return
					case msg := <-callstate.VideoCtlOut():
						bridged.Add(1)
						callstate.NotePeerVideoCtl(msg)
					}
				}
			}()
			sc := &testScreen{cols: 60, rows: 20, pixels: c.coder == "smooth"}
			screen.Set(sc)
			defer screen.Set(nil)
			pa, pb := listenUDP(t), listenUDP(t)
			a, err := StartSession(pa, pb.LocalAddr().(*net.UDPAddr), "", 30, c.mono)
			if err != nil {
				t.Fatal(err)
			}
			b, err := StartSession(pb, nil, "", 30, c.mono)
			if err != nil {
				t.Fatal(err)
			}
			for end := time.Now().Add(20 * time.Second); sc.remote.Load() < 10 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			}
			time.Sleep(2 * time.Second)
			t.Logf("bridged %d, shown %d %d", bridged.Load(), sc.remote.Load(), sc.local.Load())
			a.Stop()
			b.Stop()
			pa.Close()
			pb.Close()
		})
	}
	// every scenario, at every stage of its round
	for name, f := range netSimScenarios {
		for s := 0; s < 60; s++ {
			if st := f(time.Duration(s) * time.Second); st.ping <= 0 {
				t.Errorf("%s at %d s: no round trip", name, s)
			}
		}
	}
	if netSimSwitchPing(500*time.Millisecond) <= netSimSwitchPing(0) {
		t.Fatal("the switch's round trip")
	}
}

// pair starts two sessions talking to each other; stop ends both.
func pairOf(t *testing.T, peerCodec string) (stop func()) {
	t.Helper()
	pa, pb := listenUDP(t), listenUDP(t)
	a, err := StartSession(pa, pb.LocalAddr().(*net.UDPAddr), peerCodec, 30, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := StartSession(pb, nil, peerCodec, 30, false)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		a.Stop()
		b.Stop()
		pa.Close()
		pb.Close()
	}
}

// What changes during a call: the codecs, the camera and the microphone
// turned off and on, ghost mode, the peer playing none of our sound, a
// trace of the sound; the line closed under the call.
func TestSessionEvents(t *testing.T) {
	fakeDevices(t)
	Configure(true, true)
	t.Cleanup(func() { Configure(true, false); SetAudioCodec("amrnb"); SetGhostVoice(false) })
	mediactrl.SetVideoEnabled(true)
	sc := &testScreen{cols: 40, rows: 15}
	screen.Set(sc)
	defer screen.Set(nil)
	SetVideoCodec("say", 0, 0)
	defer SetVideoCodec("smooth", 0, 0)

	for _, c := range []struct{ ours, peers string }{{"opus", "opus"}, {"g722", "g722"}, {"amrnb", "g722"}} {
		SetAudioCodec(c.ours)
		stop := pairOf(t, c.peers)
		time.Sleep(300 * time.Millisecond)
		stop()
	}
	SetAudioCodec("amrnb")
	for _, name := range []string{"amrnb", "opus", "g722"} {
		if _, _, n, err := initAudioCodec(name); err != nil || n != 160 {
			t.Fatalf("%s: %d samples a frame, %v", name, n, err)
		}
	}

	t.Setenv("SAY_AUDIO_TRACE", filepath.Join(t.TempDir(), "trace.wav"))
	stop := pairOf(t, "")
	for end := time.Now().Add(15 * time.Second); sc.remote.Load() < 4 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	var sunk atomic.Int32
	SetSelfSink(func(codec.Frame) { sunk.Add(1) })
	callstate.SetPeerView(40, 15) // the peer says its size, after ours was guessed
	time.Sleep(200 * time.Millisecond)
	callstate.SetPeerView(0, 0) // it shows none of ours
	time.Sleep(200 * time.Millisecond)
	callstate.SetPeerView(40, 15)
	time.Sleep(200 * time.Millisecond)
	SetSelfSink(nil)
	if sunk.Load() == 0 {
		t.Fatal("our frames not handed to the sink")
	}
	SetGhostVoice(true)
	time.Sleep(400 * time.Millisecond)
	SetGhostVoice(false)
	mediactrl.SetVideoEnabled(false)
	time.Sleep(300 * time.Millisecond)
	mediactrl.SetVideoEnabled(true)
	mediactrl.SetCaptureEnabled(false)
	time.Sleep(200 * time.Millisecond)
	mediactrl.SetCaptureEnabled(true)
	callstate.SetPeerHears(false)
	time.Sleep(200 * time.Millisecond)
	callstate.SetPeerHears(true)
	time.Sleep(300 * time.Millisecond)
	stop()
}

// How a session starts: the system's voice unit (or not there), no
// microphone, a microphone that fails, stopped while it starts.
func TestSessionStartup(t *testing.T) {
	fakeDevices(t)
	Configure(true, false)
	t.Cleanup(func() { SetSystemVoice(false); SetMicrophone(true) })
	pc := listenUDP(t)
	defer pc.Close()
	start := func() (Session, error) { return StartSession(pc, nil, "", 30, false) }

	SetSystemVoice(true)
	mic := make(chan device.AudioCaptureFrame)
	close(mic)
	startSystemVoice = func(int, int, int, int, *device.PlaybackQueue, <-chan struct{}, bool, func()) (*device.Speaker, <-chan device.AudioCaptureFrame, error) {
		return nil, mic, nil
	}
	SetMicrophone(false)
	s, err := start()
	if err != nil {
		t.Fatal(err)
	}
	s.Stop()
	startSystemVoice = func(int, int, int, int, *device.PlaybackQueue, <-chan struct{}, bool, func()) (*device.Speaker, <-chan device.AudioCaptureFrame, error) {
		return nil, nil, errors.New("no unit")
	}
	if s, err = start(); err != nil { // Say's own sound then, no microphone
		t.Fatal(err)
	}
	s.Stop()
	SetSystemVoice(false)
	SetMicrophone(true)

	startMic = func(context.Context, int, int) (<-chan device.AudioCaptureFrame, error) {
		return nil, errors.New("no mic")
	}
	if s, err = start(); err != nil {
		t.Fatal("a microphone that fails: the call still goes, no voice sent:", err)
	}
	s.Stop()
	startSpeaker = func(_, _, _, _, _ int, _ *device.PlaybackQueue, _ <-chan struct{}, _ func([]int16), onStop func()) (*device.Speaker, error) {
		onStop() // the speaker gone at once
		return nil, nil
	}
	SetMicrophone(false) // no microphone to fail first
	if _, err := start(); err == nil {
		t.Fatal("a call stopped while it started")
	}
	SetMicrophone(true)
	if SetAudioCodec("nonesuch") == nil {
		t.Fatal("a codec of none")
	}
	SetMaxVideoFPS(10)
	if videoFPSCeiling() != 10 {
		t.Fatal("the frame rate's ceiling")
	}
	SetMaxVideoFPS(0)
	SetJitterLead(-1)
	SetVideoHoldDebug(false)
	SetVideoShapeHold(0)
	SetVideoBandRows(0)
	SetPeerPixels(false)
	var d *dataSession
	if d.Stop() != nil || d.Done() != nil {
		t.Fatal("no session")
	}
}
