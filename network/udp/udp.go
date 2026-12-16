package udp

import (
	"context"
	"errors"
	"fmt"
	"github.com/svanichkin/saycore/core/callstate"
	"github.com/svanichkin/saycore/core/chat"
	"github.com/svanichkin/saycore/core/screen"
	"github.com/svanichkin/saycore/snow"
	"log"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/svanichkin/saycore/codec"
	"github.com/svanichkin/saycore/device"
	"github.com/svanichkin/saycore/ghost"
	"github.com/svanichkin/saycore/logs"
	"github.com/svanichkin/saycore/mediactrl"
	"github.com/svanichkin/saycore/network/datagram"
)

var (
	useVoice    = true
	useVideo    bool
	maxVideoFPS = 0 // optional -fps cap; 0: no cap, the rate adapts to loss
	audioCodec  = "amrnb"
)

const (
	videoFPSUncapped = 60 // limiter rate without -fps; cameras deliver at most ~30
	mediaKindAudio   = datagram.KindVoice
	mediaKindVideo   = datagram.KindVideo

	// Datagram header is [kind:1 | timestamp high:7][timestamp low:8].
	mediaHeaderBytes        = datagram.HeaderBytes // packed kind and 15-bit timestamp
	mediaIndexBytes         = 2                    // timestamp bytes in internal audio/video queues
	mediaIndexMask          = datagram.IndexMask
	mediaIndexHalf          = datagram.IndexHalf
	mediaTickDuration       = datagram.Tick
	mediaTickSamples        = 32                  // 4 ms at the 8 kHz audio clock
	audioFrameTicks         = datagram.FrameTicks // 20 ms audio frame on a 4 ms common media timeline
	audioLeadMaxFrames      = 32                  // 640 ms, the largest lead (the fixed lead of v0.1.3)
	audioQuietRMS           = 300                 // frames below this RMS count as silence when shrinking the lead
	audioBufferMaxFrames    = 128                 // queue capacity: 2.56 s
	audioMaxConsecutivePLCs = 32                  // tolerate up to 640 ms of missing media before resync
	audioDTXUpdateFrames    = 8                   // AMR-NB sends a SID update at least every 8 frames in DTX
	audioQueueMaxFrames     = 64                  // 1.28 s of queued playback triggers a trim…
	videoBaseStaleThreshold = 250 * time.Millisecond
	videoMaxStaleThreshold  = 3 * time.Second
	videoMaxQueuedFrames    = 96                     // ~3 s at 30 fps
	videoAudioClockStall    = 200 * time.Millisecond // audio clock considered stopped
	videoMaxLeadTicks       = int32(videoMaxStaleThreshold / mediaTickDuration)
)

// Audio buffer settings, adjustable with -lead, -speaker-period and
// -speaker-periods (see SetJitterLead, SetSpeakerBuffer). Derived values are
// recomputed by the setters.
var (
	audioSpeakerPeriodMs     = 80                           // device period in real time (any device sample rate)
	audioSpeakerPeriodFrames = 4                            // the device period in whole 20 ms frames, rounded up
	audioSpeakerPeriods      = 4                            // device buffer: 4 periods = 320 ms
	audioPlayoutLowFrames    = audioSpeakerPeriodFrames     // conceal once less than one device period is queued
	audioBufferLeadFrames    = 6                            // jitter buffer lead: 120 ms (see SetJitterLead)
	audioQueueTargetFrames   = audioBufferLeadFrames        // queue trim target
	audioEchoRefMaxFrames    = 3 * audioSpeakerPeriodFrames // echo reference queue limit…
	audioEchoRefTargetFrames = 2 * audioSpeakerPeriodFrames // …and its trim depth
)

// SetSpeakerBuffer sets the speaker device period (ms) and number of
// periods for future sessions. Zero keeps a value. The playout and the echo
// canceller work in whole 20 ms frames: they use the period rounded up.
func SetSpeakerBuffer(periodMs, periods int) {
	if periodMs > 0 {
		audioSpeakerPeriodMs = periodMs
		audioSpeakerPeriodFrames = max(1, (periodMs+audioFrameMillis-1)/audioFrameMillis)
	}
	if periods > 0 {
		audioSpeakerPeriods = max(2, periods)
	}
	audioPlayoutLowFrames = audioSpeakerPeriodFrames
	audioEchoRefMaxFrames = 3 * audioSpeakerPeriodFrames
	audioEchoRefTargetFrames = 2 * audioSpeakerPeriodFrames
	SetJitterLead(audioBufferLeadFrames * audioFrameMillis)
}

// The audio buffers every call starts with, in the LAN and over the
// internet alike. The speaker runs like the system voice unit on macOS (an
// IO buffer of 512 frames at 48 kHz, ~10.7 ms): two 10 ms periods.
const (
	defaultSpeakerPeriodMs = 10
	defaultSpeakerPeriods  = 2
	defaultLeadMs          = 40
)

// ResetAudioSettings restores the default buffers for the next session,
// undoing -audio changes made during the previous call.
func ResetAudioSettings() {
	SetSpeakerBuffer(defaultSpeakerPeriodMs, defaultSpeakerPeriods)
	SetJitterLead(defaultLeadMs)
}

// SetJitterLead sets the jitter buffer lead (ms) for future sessions. It
// must exceed one device period and is at most audioLeadMaxFrames.
func SetJitterLead(ms int) {
	if ms <= 0 {
		return
	}
	frames := max(audioPlayoutLowFrames+1, (ms+audioFrameMillis/2)/audioFrameMillis)
	audioBufferLeadFrames = min(frames, audioLeadMaxFrames)
	audioQueueTargetFrames = audioBufferLeadFrames
}

// selfSink, when set, takes our camera's frames as they are sent (a
// phone's app shows them as its self view).
var selfSink atomic.Pointer[func(codec.Frame)]

// SetSelfSink sets (nil: takes away) where our camera's frames go.
func SetSelfSink(f func(codec.Frame)) {
	if f == nil {
		selfSink.Store(nil)
		return
	}
	selfSink.Store(&f)
}

// Configure toggles voice/video capture for future UDP sessions.
func Configure(enableVoice, enableVideo bool) {
	useVoice = enableVoice
	useVideo = enableVideo
}

// micEnabled is false with -nomic: the session only plays the peer's audio.
var micEnabled = true

// SetMicrophone enables or disables microphone capture for future sessions.
func SetMicrophone(enabled bool) {
	micEnabled = enabled
}

// systemVoice (-sysaudio) runs the call's audio through the system's voice
// processing (macOS VoiceProcessingIO; the Windows Voice Capture DSP for
// the microphone) instead of Say's own echo canceller. Falls back to Say's
// own audio where unavailable.
var systemVoice bool

// SetSystemVoice selects the system voice unit for future sessions.
func SetSystemVoice(enabled bool) {
	systemVoice = enabled
}

// SetAudioCodec selects the codec used by future voice sessions.
func SetAudioCodec(name string) error {
	switch name {
	case "opus", "amrnb", "g722":
		audioCodec = name
		return nil
	default:
		return fmt.Errorf("unsupported audio codec %q (choose opus, amrnb or g722)", name)
	}
}

// SetMaxVideoFPS clamps and sets the desired max FPS for video capture/encoding.
func SetMaxVideoFPS(fps int) {
	maxVideoFPS = max(fps, 0)
}

// videoFPSCeiling returns the highest rate the sender may use: the -fps cap
// if set, otherwise videoFPSUncapped (above any camera, so the camera's own
// rate is what goes out).
func videoFPSCeiling() int {
	if maxVideoFPS > 0 {
		return maxVideoFPS
	}
	return videoFPSUncapped
}

// maxMediaDatagram is the largest media datagram we send. Every frame within
// codec.MaxFrameCells fits, with room below the 65507-byte IPv4 UDP limit.
const maxMediaDatagram = 60000

// isFatalSendError reports whether a UDP send error means the socket is gone.
// Everything else (timeouts, ICMP-triggered "connection refused", "no buffer
// space", "message too long") only loses that one packet.
func isFatalSendError(err error) bool {
	return errors.Is(err, net.ErrClosed)
}

// sendErrorLog rate-limits logging of non-fatal send errors, which can repeat
// for every packet while the peer is unreachable.
type sendErrorLog struct {
	mu      sync.Mutex
	last    time.Time
	dropped int
}

var sendErrLog sendErrorLog

func (l *sendErrorLog) report(kind string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.last) < time.Second {
		l.dropped++
		return
	}
	log.Printf("[%s/udp] send failed (packet dropped, %d more since last report): %v", kind, l.dropped, err)
	l.last = time.Now()
	l.dropped = 0
}

// mediaIndex maps local monotonic capture time onto the common media timeline.
// It wraps at 15 bits; modular deltas are unambiguous for differences shorter
// than half the 131.072 second cycle.
func mediaIndex(epoch, capturedAt time.Time) uint16 {
	return datagram.Index(epoch, capturedAt)
}

func encodeMediaHeader(kind byte, index uint16) [mediaHeaderBytes]byte {
	return datagram.Header(kind, index)
}

func decodeMediaHeader(header []byte) (kind byte, index uint16, ok bool) {
	return datagram.ParseHeader(header)
}

func mediaIndexDelta(newer, older uint16) int32 {
	return datagram.Delta(newer, older)
}

func advanceMediaIndex(index uint16, ticks int32) uint16 {
	return datagram.Advance(index, ticks)
}

// peerSizeWait is how long video waits for the peer to say what size it
// shows it at, before it goes at the size we show the peer's at.
const peerSizeWait = 3 * time.Second

// Session is a call's media running: Stop ends it, Done closes once it
// has ended.
type Session interface {
	Stop() error
	Done() <-chan struct{}
}

// dataSession represents a running UDP voice session that may also multiplex
// optional video frames over the same PacketConn.
type dataSession struct {
	stop func() error
	done <-chan struct{}
}

// Stop requests the session to terminate and waits for all goroutines to finish.
func (vs *dataSession) Stop() error {
	if vs == nil || vs.stop == nil {
		return nil
	}
	return vs.stop()
}

// Done returns a channel that is closed once the session has fully terminated.
func (vs *dataSession) Done() <-chan struct{} {
	if vs == nil {
		return nil
	}
	return vs.done
}

// StartSession establishes a unidirectional or bidirectional UDP voice channel using the
// selected speech codec
// for audio and malgo for playback. If a camera stream is active and enableVideo is true,
// TextFrame-encoded video frames are also sent over the same PacketConn, prefixed with a frame
// type byte.
//
// peerCodec is the codec the peer encodes its voice with, as announced in
// the handshake; "" (an older peer) means it uses ours. peerProto is the
// peer's protocol version: it decides the video formats we may send.
// peerMono: the peer shows only brightness (a colour filter), so its video
// is sent without colour.
func StartSession(pc net.PacketConn, remote *net.UDPAddr, peerCodec string, peerProto int, peerMono bool) (Session, error) {
	sessionCtx, cancelSession := context.WithCancel(context.Background())
	stopCh := make(chan struct{})
	pc = newMediaPacketConn(pc, stopCh)
	if netSim != "" {
		pc = newSimPacketConn(pc, netSim, stopCh) // -netsim: a simulated bad path for our media
	}
	var stopOnce sync.Once
	var cleanupOnce sync.Once
	var wg sync.WaitGroup
	var stop func()

	// Peer address is learned from first inbound packet if nil.
	var peerMu sync.Mutex
	peer := remote
	getPeer := func() *net.UDPAddr {
		peerMu.Lock()
		defer peerMu.Unlock()
		return peer
	}
	setPeer := func(ua *net.UDPAddr) { // the receiver's: an address
		peerMu.Lock()
		peer = &net.UDPAddr{IP: append([]byte(nil), ua.IP...), Port: ua.Port}
		peerMu.Unlock()
		log.Printf("[voice/udp] peer set to %s", peer.String())
	}

	// ======== Audio codec and buffers ========
	var (
		enc          audioEncoder
		dec          audioDecoder
		aec          *audioEcho
		frameSamples int
		mediaEpoch   = time.Now()

		audioMicIn <-chan device.AudioCaptureFrame

		audioNetIn      chan []byte
		audioSpeakerOut *device.PlaybackQueue

		curSpeaker       atomic.Pointer[device.Speaker]
		usingSystemVoice bool // -sysaudio: one system unit plays and records

		videoCamIn         <-chan device.CameraFrame
		videoNetIn         chan []byte
		videoSelfScreenOut chan *codec.TextFrame
		videoPeerScreenOut chan *codec.TextFrame
	)

	// Install the stop callback before starting either audio device.
	stop = func() {
		stopOnce.Do(func() {
			close(stopCh)
			cancelSession()
		})
	}
	cleanup := func() {
		cleanupOnce.Do(func() {
			stop()
			if sp := curSpeaker.Swap(nil); sp != nil {
				sp.Close()
			}
			// Cancellation is asynchronous. Do not let the next call open devices
			// while the previous capture goroutines are still closing them.
			if audioMicIn != nil {
				for range audioMicIn {
				}
			}
			if videoCamIn != nil {
				for range videoCamIn {
				}
			}
			screen.Get().ClearFrames()
		})
	}
	started := false
	defer func() {
		if !started {
			cleanup()
		}
	}()

	// A cold camera start can take over a second. Complete it before starting
	// audio: otherwise microphone samples and AEC reference accumulate while
	// there is no sender to consume them, making the first call unlike a reconnect.
	if useVideo {
		videoCamIn = cameraWhileOn(sessionCtx) // running only while our camera is on
		videoSelfScreenOut = make(chan *codec.TextFrame, 1)
		videoPeerScreenOut = make(chan *codec.TextFrame, 1)
		videoNetIn = make(chan []byte, 16) // Yggdrasil delivers bursts; keep them for the decoder
		screen.Get().Start(context.Background())
	}

	if useVoice {
		// Init codec
		var err error
		enc, dec, frameSamples, err = initAudioCodec(audioCodec)
		if err != nil {
			return nil, err
		}
		// Each side encodes with its own codec; decode the peer's voice
		// with the one it announced, so -audio-codec may differ.
		rxCodec := audioCodec
		if peerCodec != "" && peerCodec != audioCodec {
			// every codec here makes 20 ms frames (a test checks)
			_, peerDec, _, err := initAudioCodec(peerCodec)
			if err != nil {
				log.Printf("[audio] the peer sends %q, which this version cannot decode: %v", peerCodec, err)
				rxCodec = peerCodec
				chat.AddNote(chat.NoteUnknownCodec, peerCodec)
			} else {
				dec, rxCodec = peerDec, peerCodec
			}
		}
		log.Printf("[audio] sending voice as %s, receiving %s", audioCodec, rxCodec)
		if rxCodec != audioCodec {
			chat.AddNote(chat.NoteCodecs, audioCodecLabel(audioCodec), audioCodecLabel(rxCodec))
		}
		audioSpeakerOut = device.NewPlaybackQueue(audioBufferMaxFrames)
		audioNetIn = make(chan []byte, audioBufferMaxFrames)

		if systemVoice {
			// The system unit cancels echo itself: no AEC of ours, and the
			// microphone comes from the same unit as the speaker.
			sp, micIn, err := startSystemVoice(audioSampleRate, mediaTickSamples, audioSampleRate*audioSpeakerPeriodMs/1000, audioSpeakerPeriods,
				audioSpeakerOut, stopCh, micEnabled, stop)
			if err != nil {
				log.Printf("[audio] system voice unavailable, using Say's own audio: %v", err)
			} else {
				log.Printf("[audio] system voice processing (-sysaudio): the system cancels echo")
				usingSystemVoice = true
				curSpeaker.Store(sp)
				audioMicIn = micIn
				if !micEnabled {
					log.Printf("[audio] microphone disabled (-nomic)")
				}
			}
		}
	}
	if useVoice && !usingSystemVoice {
		aec = must(newAudioEcho(frameSamples)) // the codec's frames: it cannot fail
		onRender := aec.playback
		log.Printf("[audio] speaker buffer %d ms (%d x %d ms), jitter buffer lead %d ms",
			audioSpeakerPeriodMs*audioSpeakerPeriods, audioSpeakerPeriods, audioSpeakerPeriodMs, audioBufferLeadFrames*audioFrameMillis)
		// No speaker (none on the machine, or held by another program): the
		// call goes on, as without a camera; the voice heard is dropped (the
		// queue drops its oldest frames).
		if sp, err := startSpeaker(audioSampleRate, audioChannels, audioSampleRate*audioSpeakerPeriodMs/1000, audioSpeakerPeriods,
			mediaTickSamples, audioSpeakerOut, stopCh, onRender, stop); err != nil {
			log.Printf("[audio] no speaker, the voice heard is not played: %v", err)
		} else {
			// Echo of rendered audio reaches the mic about one device buffer later.
			delay := min(sp.LatencySamples()-audioSampleRate*audioEchoDelayMarginMs/1000, audioEchoMaxDelaySamples)
			aec.setSpeakerPeriod(audioSpeakerPeriodFrames)
			aec.setReferenceDelay(delay)
			log.Printf("[audio/aec] reference delay %d ms (speaker buffer %d ms)", delay*1000/audioSampleRate, sp.LatencySamples()*1000/audioSampleRate)
			curSpeaker.Store(sp)
		}

		// Open capture last, immediately before starting its consumer.
		if micEnabled {
			// No microphone: the call goes on as with -nomic, no voice sent.
			mic, err := startMic(sessionCtx, audioSampleRate, audioChannels)
			if err != nil {
				log.Printf("[audio] no microphone, no voice sent: %v", err)
			} else {
				audioMicIn = mic
			}
		} else {
			// Listen only: no capture, so no audio is sent (the sender exits).
			log.Printf("[audio] microphone disabled (-nomic)")
		}
	}
	if err := sessionCtx.Err(); err != nil {
		return nil, fmt.Errorf("media stopped during startup: %w", err)
	}

	voice := &voiceMux{} // voice frames waiting for a datagram, shared with video
	startSender(&wg, pc, stop, stopCh, getPeer, enc, aec, frameSamples, mediaEpoch, audioMicIn, videoCamIn, videoSelfScreenOut, videoPeerScreenOut, voice,
		videoPeer{
			mono: peerMono,
		})

	// ======== Video screen layer: queues → local/remote slots ========
	if useVideo && (videoSelfScreenOut != nil || videoPeerScreenOut != nil) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			showFrames(stopCh, videoSelfScreenOut, videoPeerScreenOut)
		}()
	}

	// ======== Receiver and decoders ========
	startReceiver(&wg, pc, stopCh, audioNetIn, videoNetIn, getPeer, setPeer)

	if useVoice && audioNetIn != nil && audioSpeakerOut != nil {
		startAudioReceiver(&wg, dec, frameSamples, stopCh, audioNetIn, audioSpeakerOut)
	}
	if useVideo && videoNetIn != nil {
		// The speaker is closed only once the receivers have ended (cleanup,
		// after wg): its clock is there as long as they ask it.
		var playbackIndex func() (uint16, bool)
		if sp := curSpeaker.Load(); sp != nil {
			playbackIndex = sp.PlaybackIndex
		}
		startVideoReceiver(&wg, stopCh, videoNetIn, videoPeerScreenOut, playbackIndex)
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		cleanup()
		close(done)
	}()

	stopFunc := func() error {
		stop()
		<-done
		return nil
	}

	started = true
	return &dataSession{stop: stopFunc, done: done}, nil
}

// showFrames shows our frames and the peer's on the screen until stopCh
// (their senders send pictures only, and never close them).
func showFrames(stopCh <-chan struct{}, self, peer <-chan *codec.TextFrame) {
	for {
		select {
		case <-stopCh:
			return
		case tv := <-self:
			if !mediactrl.VideoEnabled() {
				continue // one encoded just before the camera went off
			}
			if sc := screen.Get(); sc.SetLocal(tv) {
				sc.Redraw()
			}
		case tv := <-peer:
			callstate.NoteRxVideoFrame() // the figure under the peer's view, every screen's
			screen.TellRemote(tv)        // those watching the peer apart (api.WatchPeer)
			if sc := screen.Get(); sc.SetRemote(tv) {
				sc.Redraw()
			}
		}
	}
}

// The call's sound devices (a test's own: none opened).
var (
	startSpeaker     = device.StartSpeaker
	startMic         = device.StartMicrophoneStream
	startSystemVoice = device.StartSystemVoice
)

// startSender launches goroutines responsible for sending:
//   - audio: mic → selected speech codec → UDP (mediaKindAudio)
//   - video: camera → TextFrame → UDP (mediaKindVideo)
func startSender(wg *sync.WaitGroup, pc net.PacketConn, stop func(),
	stopCh <-chan struct{}, getPeer func() *net.UDPAddr, enc audioEncoder, aec *audioEcho, frameSamples int,
	mediaEpoch time.Time, audioMicIn <-chan device.AudioCaptureFrame, videoCamIn <-chan device.CameraFrame,
	videoSelfScreenOut chan *codec.TextFrame, videoPeerScreenOut chan *codec.TextFrame,
	voice *voiceMux, peer videoPeer,
) {
	if useVoice {
		startAudioSender(wg, pc, stop, stopCh, getPeer, enc, aec, frameSamples, mediaEpoch, audioMicIn, voice)
	}
	if useVideo {
		startVideoSender(wg, pc, stop, stopCh, getPeer, mediaEpoch, videoCamIn, videoSelfScreenOut, videoPeerScreenOut, voice, peer)
	}
}

// startVideoSender: camera → TextFrame layers → UDP (mediaKindVideo), see
// video_layers.go.
func startVideoSender(wg *sync.WaitGroup, pc net.PacketConn, stop func(),
	stopCh <-chan struct{}, getPeer func() *net.UDPAddr,
	mediaEpoch time.Time, videoCamIn <-chan device.CameraFrame,
	videoSelfScreenOut chan *codec.TextFrame, videoPeerScreenOut chan *codec.TextFrame,
	voice *voiceMux, peer videoPeer,
) {
	_ = videoPeerScreenOut

	if !useVideo || videoCamIn == nil {
		return
	}

	// ======== Video sender: camera → textFrame layers → UDP ========
	if peer.mono {
		log.Printf("[video] the peer shows brightness only: sending without colour")
	}
	tx := newVideoTx(pc, stop, stopCh, getPeer, mediaEpoch, videoSelfScreenOut, voice, peer)
	wg.Add(1)
	go func() {
		defer wg.Done()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		fpsLimiter := time.NewTicker(time.Second / time.Duration(videoFPSCeiling()))
		defer fpsLimiter.Stop()
		tx.pace = fpsLimiter.C
		// The camera turned off: no frames come (cameraWhileOn stops it),
		// so it is told here; back on, keyframes.
		turned := make(chan struct{}, 1)
		defer mediactrl.Subscribe(func(mediactrl.State) {
			select {
			case turned <- struct{}{}:
			default:
			}
		})()

		for {
			select {
			case <-stopCh:
				return
			case <-turned:
				tx.turned()
			case msg := <-callstate.PeerVideoCtl():
				tx.control(msg)
			case <-tick.C:
				tx.stats()
			case frame, ok := <-videoCamIn:
				if !ok || !tx.frame(frame) {
					return
				}
			}
		}
	}()
}

// videoTx is the video sender's state (startVideoSender's loop).
type videoTx struct {
	pc         net.PacketConn
	stop       func()
	stopCh     <-chan struct{}
	getPeer    func() *net.UDPAddr
	peerView   func() (cols, rows int, ok, none bool) // callstate.PeerView (a test's own)
	mediaEpoch time.Time
	selfOut    chan *codec.TextFrame // our own view
	voice      *voiceMux
	layers     *layerSender
	preview    *codec.Encoder   // our own view's cells
	pace       <-chan time.Time // a frame may go (videoFPSCeiling)

	sentPkts, sentBytes      uint64
	frames                   uint64
	framesSent               int // frames that went to the peer (the caption's)
	tEncodeLocal, tEncodeNet time.Duration
	tEyes                    time.Duration // ghost mode's cover
	cameraOff                bool          // mediactrl turned the camera off
	peerHidden               bool          // the peer shows none of our video (asked 0x0)
	eyes                     *ghost.Eyes   // ghost mode: the eyes covered
	eyesShown                bool
	sendStart                time.Time
	sendingStarted           time.Time
	lastRateSample           time.Time
	guessedSize              bool // the peer's size is ours for it (see peerSizeWait)
	videoSeq                 byte // the datagram counter
	lastWhy                  string
}

func newVideoTx(pc net.PacketConn, stop func(), stopCh <-chan struct{}, getPeer func() *net.UDPAddr,
	mediaEpoch time.Time, selfOut chan *codec.TextFrame, voice *voiceMux, peer videoPeer) *videoTx {
	now := time.Now()
	return &videoTx{pc: pc, stop: stop, stopCh: stopCh, getPeer: getPeer, peerView: callstate.PeerView, mediaEpoch: mediaEpoch,
		selfOut: selfOut, voice: voice, layers: newLayerSender(peer.mono), preview: initVideoCodec(screen.Get().Mono()),
		eyesShown: true, sendStart: now, sendingStarted: now, lastRateSample: now}
}

// sentAt maps a media index (a frame's capture, on the media clock) back
// to the sender's time: the newest such index not after now.
func (t *videoTx) sentAt(index uint16) time.Duration {
	now := time.Now()
	back := (mediaIndex(t.mediaEpoch, now) - index) & mediaIndexMask
	return now.Add(-time.Duration(back) * mediaTickDuration).Sub(t.sendStart)
}

// turned: the camera's switch moved.
func (t *videoTx) turned() {
	if !mediactrl.VideoEnabled() && !t.cameraOff {
		t.cameraOff = true
		log.Printf("[video] camera off")
	}
}

// control takes a message from the peer's receiver.
func (t *videoTx) control(msg []byte) {
	t.layers.control(time.Since(t.sendStart), msg, t.sentAt)
	if t.layers.rc.why != t.lastWhy {
		t.lastWhy = t.layers.rc.why
		logs.LogV("[video/udp] rate %.0f kbit/s, cut at %s", t.layers.rc.rate, t.lastWhy)
	}
}

// stats logs and publishes the second's sending.
func (t *videoTx) stats() {
	elapsed := time.Since(t.lastRateSample)
	rateKBps := kbPerSecond(t.sentBytes, elapsed)
	logs.LogV("[video/udp] tx: %d pkts, %.2f kB/s, rate %.0f kbit/s, grid %dx%d in %d bands",
		t.sentPkts, rateKBps, t.layers.rc.rate, t.layers.hiCols, t.layers.hiRows, len(t.layers.hi))
	callstate.UpdateTxVideoRate(rateKBps)
	callstate.UpdateTxVideoFPS(int(float64(t.framesSent)/elapsed.Seconds() + 0.5))
	if t.frames > 0 {
		logs.LogV("[video/prof] fps=%d encodeLocal=%.1fms encodeNet=%.1fms eyes=%.1fms",
			t.frames,
			float64(t.tEncodeLocal/time.Millisecond)/float64(t.frames),
			float64(t.tEncodeNet/time.Millisecond)/float64(t.frames),
			t.tEyes.Seconds()*1000/float64(t.frames),
		)
	}
	t.sentPkts, t.sentBytes = 0, 0
	t.frames, t.framesSent = 0, 0
	t.tEncodeLocal, t.tEncodeNet, t.tEyes = 0, 0, 0
	t.lastRateSample = time.Now()
}

// kbPerSecond is n bytes over elapsed in kB/s (a second when no time
// passed: a clock that did not move).
func kbPerSecond(n uint64, elapsed time.Duration) float64 {
	if elapsed <= 0 {
		elapsed = time.Second
	}
	return float64(n) / 1024 / elapsed.Seconds()
}

// frame sends a camera frame (and shows it in our own view); false: the
// sender stops.
func (t *videoTx) frame(frame device.CameraFrame) bool {
	if frame.Data == nil {
		return true
	}
	// The camera switched off (mediactrl): a frame of it still on its way
	// goes nowhere, and the peer's pane loses the signal. Back on,
	// keyframes: the peer may have dropped what it held meanwhile.
	if !mediactrl.VideoEnabled() {
		t.turned()
		return true
	}
	if t.cameraOff {
		t.cameraOff = false
		t.layers.forceKeyframes()
		log.Printf("[video] camera on")
	}
	select {
	case <-t.pace:
	case <-t.stopCh:
		return false
	}
	t.frames++

	// Ghost mode: the eyes covered, or the last frame so, before anything
	// else has the frame (our own view too).
	if !GhostVoice() {
		t.eyes, t.eyesShown = nil, true
	} else {
		if t.eyes == nil {
			t.eyes = ghost.NewEyes()
			t.eyes.Noise = eyesNoise
		}
		var shown bool
		t.eyes.Accent = ghost.Accent()
		start := time.Now()
		frame.Data, shown = t.eyes.Frame(frame.Data, frame.Width, frame.Height, time.Since(t.sendStart))
		t.tEyes += time.Since(start)
		if frame.Data == nil {
			return true
		}
		if shown != t.eyesShown {
			t.eyesShown = shown
			logs.LogV("[ghost] eyes found: %v", shown)
		}
	}

	rawFrame := codec.Frame{Data: frame.Data, Width: frame.Width, Height: frame.Height}
	if sink := selfSink.Load(); sink != nil {
		(*sink)(rawFrame)
	}
	selfCols, selfRows, selfOK := screen.Get().SelfSlot()
	peerCols, peerRows, peerOK, peerNone := t.peerView()
	// The peer shows none of our video (protocol 20: it asked for 0x0):
	// none is sent. Asked again, keyframes: it may have dropped what it
	// held meanwhile.
	if peerNone != t.peerHidden {
		t.peerHidden = peerNone
		if t.peerHidden {
			log.Printf("[video] the peer shows none of our video: none sent")
		} else {
			t.layers.forceKeyframes()
			log.Printf("[video] the peer shows our video again")
		}
	}
	if !peerOK && !peerNone && selfOK && time.Since(t.sendingStarted) >= peerSizeWait {
		// The peer has not said what size it shows our video at (it could
		// not tell, or an older build failed to): send it at the size we
		// show its video at, rather than nothing.
		peerCols, peerRows, peerOK = selfCols, selfRows, true
		if !t.guessedSize {
			log.Printf("[video/udp] the peer has not said what size it shows our video at: sending %dx%d", peerCols, peerRows)
			t.guessedSize = true
		}
	} else if peerOK && t.guessedSize {
		log.Printf("[video/udp] the peer asks for %dx%d now", peerCols, peerRows)
		t.guessedSize = false
	}
	var addr *net.UDPAddr
	if peerOK {
		addr = t.getPeer()
	}

	// ----- local preview (self view) -----
	if selfOK {
		t.showSelf(rawFrame, selfCols, selfRows)
	}
	if addr == nil {
		return true
	}

	// ----- the layers, over the network -----
	now := time.Since(t.sendStart)
	t.layers.setPane(now, peerCols, peerRows)
	start := time.Now()
	packets, err := t.layers.frame(now, rawFrame)
	t.tEncodeNet += time.Since(start)
	if err != nil {
		log.Printf("[video/udp] Encode net: %v", err)
		return true
	}
	header := encodeMediaHeader(mediaKindVideo, mediaIndex(t.mediaEpoch, frame.CapturedAt))
	if len(packets) > 0 {
		t.framesSent++ // nothing changed in it: no packets, not a frame sent
	}
	for k := range packets {
		p := &packets[k]
		var voiceFirst uint16
		var voiceFrames [][]byte
		if k == 0 {
			// Voice frames waiting for their datagram ride along.
			voiceFirst, voiceFrames, _ = t.voice.takeFrames()
		}
		out := make([]byte, 0, mediaHeaderBytes+videoSeqBytes+videoFlagsBytes+p.size()+64)
		out = append(out, header[:]...)
		out = appendVideoHead(out, t.videoSeq, voiceFirst, voiceFrames)
		// The voice riding along counts as the voice's, not the video's.
		rode := 0
		if len(voiceFrames) > 0 {
			rode = len(out) - mediaHeaderBytes - videoSeqBytes - videoFlagsBytes
		}
		out = appendLayerHead(out, p.head)
		out = append(out, p.frame...)
		// within maxMediaDatagram: the bands are cut to fit it
		t.videoSeq++
		n, err := t.pc.WriteTo(out, addr)
		if err != nil {
			// A lost video datagram is harmless; only a closed socket ends the session.
			if !isFatalSendError(err) {
				sendErrLog.report("video", err)
				continue
			}
			log.Printf("[video/udp] send: %v", err)
			if t.stop != nil {
				t.stop()
			}
			return false
		}
		t.sentPkts++
		if n > mediaHeaderBytes+rode {
			t.sentBytes += uint64(n - mediaHeaderBytes - rode) // exclude packed media header
			t.voice.rode(rode)
		}
	}
	return true
}

// eyesNoise is ghost mode's noise where the eyes are covered: a TV's snow.
func eyesNoise(w, h int) []byte { return snow.Pixels(w, h, time.Now()).Y }

// showSelf shows the frame in our own view, cols x rows cells. The self
// view never leaves this process: no palette or payload. With smooth video
// in the window: the camera's pixels.
func (t *videoTx) showSelf(f codec.Frame, cols, rows int) {
	start := time.Now()
	var selfView *codec.TextFrame
	var err error
	if videoSmooth && screen.Get().Pixels() {
		selfView = pixelSelfView(f, cols, rows)
	} else {
		selfView, err = t.preview.SelfView(f, cols, rows)
	}
	t.tEncodeLocal += time.Since(start)
	if err != nil {
		log.Printf("[video/udp] Encode local: %v", err)
		return
	}
	if t.selfOut != nil {
		showLatest(t.selfOut, selfView)
	}
}

// showLatest puts f in out, in place of one waiting there: the screen
// shows the newest (this goroutine out's only writer, so then there is room).
func showLatest(out chan *codec.TextFrame, f *codec.TextFrame) {
	select {
	case out <- f:
	default:
		select {
		case <-out:
		default: // the screen took it meanwhile
		}
		out <- f
	}
}

// startReceiver launches a goroutine that reads UDP packets, demuxes frame types, and forwards
// audio and video payloads to dedicated decoder goroutines.
func startReceiver(wg *sync.WaitGroup, pc net.PacketConn,
	stopCh <-chan struct{}, netAudioIn chan []byte, netVideoIn chan []byte,
	getPeer func() *net.UDPAddr, setPeer func(*net.UDPAddr)) {
	wg.Add(1)
	go func() {
		defer wg.Done()

		buf := make([]byte, 65535)

		var (
			rxAudioPkts, rxAudioBytes uint64
			rxVideoPkts, rxVideoBytes uint64
			lastRateSample            = time.Now()
			lastRxAudio, lastRxVideo  uint16
			haveRxAudio, haveRxVideo  bool
		)
		publishRxRates := func(force bool) {
			now := time.Now()
			elapsed := now.Sub(lastRateSample)
			if !force && elapsed < time.Second {
				return
			}

			if useVoice {
				audioRate := kbPerSecond(rxAudioBytes, elapsed)
				logs.LogV("[voice/udp] rx: %d pkts, %.2f kB/s", rxAudioPkts, audioRate)
				callstate.UpdateRxAudioRate(audioRate)
				rxAudioPkts, rxAudioBytes = 0, 0
			}
			if haveRxAudio && haveRxVideo {
				// Sender clocks: audio and video stamps should stay within a frame or two.
				logs.LogV("[av/rx] newest audio - newest video = %d ms",
					mediaIndexDelta(lastRxAudio, lastRxVideo)*int32(mediaTickDuration/time.Millisecond))
			}
			if useVideo {
				videoRate := kbPerSecond(rxVideoBytes, elapsed)
				logs.LogV("[video/udp] rx: %d pkts, %.2f kB/s", rxVideoPkts, videoRate)
				callstate.UpdateRxVideoRate(videoRate)
				rxVideoPkts, rxVideoBytes = 0, 0
			}
			lastRateSample = now
		}
		defer publishRxRates(true)

		var deadlineSetter interface {
			SetReadDeadline(time.Time) error
		}
		if ds, ok := pc.(interface {
			SetReadDeadline(time.Time) error
		}); ok {
			deadlineSetter = ds
		}

		for {
			select {
			case <-stopCh:
				return
			default:
			}

			publishRxRates(false)

			if deadlineSetter != nil {
				_ = deadlineSetter.SetReadDeadline(time.Now().Add(time.Second))
			}
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					log.Printf("[voice/udp] read timeout: %v", err)
					continue
				}
				log.Printf("[voice/udp] read error: %v", err)
				return
			}
			if ua, ok := from.(*net.UDPAddr); ok {
				cur := getPeer()
				if cur == nil {
					setPeer(ua)
				} else if !ua.IP.Equal(cur.IP) || ua.Port != cur.Port {
					// Ignore packets from unexpected peers.
					continue
				}
			}
			// The call is alive, whatever the control connection does.
			callstate.NotePeerHeard()

			if n < mediaHeaderBytes+1 {
				continue
			}
			t, index, _ := decodeMediaHeader(buf[:mediaHeaderBytes]) // a whole header: n is more
			payload := buf[mediaHeaderBytes:n]

			switch t {
			case mediaKindAudio:
				lastRxAudio, haveRxAudio = index, true
				rxAudioPkts++
				rxAudioBytes += uint64(len(payload))
				if netAudioIn == nil {
					continue
				}
				frames, err := splitAudioBundle(payload)
				if err != nil {
					logs.LogV("[voice/udp] %v (%d bytes)", err, len(payload))
					continue
				}
				for k, frame := range frames {
					queueAudioFrame(netAudioIn, advanceMediaIndex(index, int32(k)*audioFrameTicks), frame)
				}

			default: // mediaKindVideo: the kind is one bit
				lastRxVideo, haveRxVideo = index, true
				rxVideoPkts++
				rxVideoBytes += uint64(len(payload))
				seq, voiceFirst, voiceFrames, video, err := splitVideoHead(payload)
				if err != nil {
					logs.LogV("[video/udp] %v (%d bytes)", err, len(payload))
					continue
				}
				if len(voiceFrames) > 0 {
					lastRxAudio, haveRxAudio = advanceMediaIndex(voiceFirst, int32(len(voiceFrames)-1)*audioFrameTicks), true
					// The voice riding along counts as the voice's, not the
					// video's: its index, length and bundle, as the sender
					// counts it.
					rode := uint64(len(payload) - videoSeqBytes - videoFlagsBytes - len(video))
					rxVideoBytes -= rode
					rxAudioBytes += rode
					for k, frame := range voiceFrames {
						if netAudioIn != nil {
							queueAudioFrame(netAudioIn, advanceMediaIndex(voiceFirst, int32(k)*audioFrameTicks), frame)
						}
					}
				}
				if netVideoIn == nil {
					continue
				}
				// The video scheduler gets media index, frame counter, frame;
				// buf is reused on the next ReadFrom.
				pkt := make([]byte, mediaIndexBytes+videoSeqBytes+len(video))
				pkt[0], pkt[1], pkt[2] = byte(index>>8), byte(index), seq
				copy(pkt[mediaIndexBytes+videoSeqBytes:], video)
				queueVideo(netVideoIn, pkt)
			}
		}
	}()
}

// queueVideo hands a received video datagram to the decoder; a full queue
// drops its oldest: a decode backlog must not turn into latency.
func queueVideo(netVideoIn chan []byte, pkt []byte) {
	select {
	case netVideoIn <- pkt:
		return
	default:
	}
	select {
	case <-netVideoIn:
	default:
	}
	select {
	case netVideoIn <- pkt:
	default:
		logs.LogV("[video/udp] drop rx video frame (queue full)")
	}
}

// queueAudioFrame hands one received speech frame, with its media index, to
// the audio decoder (copied: the receive buffer is reused). A full queue
// drops its oldest frame rather than block the receiver.
func queueAudioFrame(netAudioIn chan []byte, index uint16, frame []byte) {
	pkt := make([]byte, mediaIndexBytes+len(frame))
	pkt[0], pkt[1] = byte(index>>8), byte(index)
	copy(pkt[mediaIndexBytes:], frame)
	select {
	case netAudioIn <- pkt:
		return
	default:
	}
	select {
	case <-netAudioIn:
		logs.LogV("[voice/udp] drop rx audio frame (queue full, dropped oldest; voice #%d queued)", index)
	default:
	}
	select {
	case netAudioIn <- pkt:
	default:
		logs.LogV("[voice/udp] drop rx audio frame (queue full, dropped newest: voice #%d)", index)
	}
}

// audioPacketsExpected returns how many packets the sender transmitted in a
// timestamp gap of delta ticks, counting the packet that ends the gap. After a
// SID frame the sender is in DTX and only transmits a SID update every
// audioDTXUpdateFrames frames, so suppressed silence is not loss; only a missed
// update is.
func audioPacketsExpected(delta int32, afterSID bool) int32 {
	frames := (delta + audioFrameTicks/2) / audioFrameTicks
	if frames < 1 {
		frames = 1
	}
	if afterSID {
		return 1 + (frames-1)/audioDTXUpdateFrames
	}
	return frames
}

// startAudioReceiver launches a goroutine that decodes speech payloads from
// netAudioIn and keeps speakerOut continuously fed (see audioPlayout).
func startAudioReceiver(wg *sync.WaitGroup, dec audioDecoder, frameSamples int,
	stopCh <-chan struct{}, netAudioIn <-chan []byte, speakerOut *device.PlaybackQueue) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		device.AudioThread() // it feeds the speaker: see device.AudioThread
		callstate.UpdateRxAudioLoss(0)
		playout := newAudioPlayout(dec, frameSamples, speakerOut)
		// Well below one 20 ms frame, so a slot is concealed before the
		// speaker's queue empties.
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()

		for {
			select {
			case <-stopCh:
				return
			case <-tick.C:
				if mediactrl.PlaybackEnabled() {
					playout.onTick()
				}
			case pkt, ok := <-netAudioIn:
				if !ok {
					return
				}
				if !mediactrl.PlaybackEnabled() {
					playout.reset()
					callstate.UpdateRxAudioLoss(0)
					continue
				}
				if len(pkt) <= mediaIndexBytes {
					continue
				}
				index := uint16(pkt[0])<<8 | uint16(pkt[1])
				playout.onPacket(index, pkt[mediaIndexBytes:], time.Now())
			}
		}
	}()
}

// startVideoReceiver launches a goroutine that decodes the video layers
// from netVideoIn (video_layers.go) and shows the picture in step with the
// sound, independently of the audio receive loop.
func startVideoReceiver(wg *sync.WaitGroup,
	stopCh <-chan struct{}, netVideoIn <-chan []byte, screenOut chan *codec.TextFrame,
	playbackIndex func() (uint16, bool)) {
	rx := newVideoRx(screenOut, playbackIndex)
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(4 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				now := time.Now()
				rx.drain(now)
				rx.layers.report(now)
				rx.presentDue()
			case pkt, ok := <-netVideoIn:
				if !ok {
					return
				}
				rx.packet(pkt)
			}
		}
	}()
}

// videoRx is the video receiver's state (startVideoReceiver's loop): the
// bands decoded, the pictures waiting for their sound.
type videoRx struct {
	layers        *layerReceiver
	screenOut     chan *codec.TextFrame
	playbackIndex func() (uint16, bool) // the sound's clock (nil: none)
	queue         []timedFrame
	lastFrameAt   time.Time
	loss          videoLossMeter

	playbackSeen     bool
	lastPlayback     uint16
	lastPlaybackMove time.Time
	syncLogAt        time.Time
	newestIndex      uint16
	haveNewest       bool
}

// timedFrame is a picture waiting for its sound: its media index.
type timedFrame struct {
	index uint16
	frame *codec.TextFrame
}

func newVideoRx(screenOut chan *codec.TextFrame, playbackIndex func() (uint16, bool)) *videoRx {
	return &videoRx{layers: newLayerReceiver(callstate.SendVideoCtl), screenOut: screenOut,
		playbackIndex: playbackIndex, queue: make([]timedFrame, 0, videoMaxQueuedFrames)}
}

// display shows a picture.
func (r *videoRx) display(frame *codec.TextFrame) {
	if frame != nil && r.screenOut != nil {
		showLatest(r.screenOut, frame)
	}
}

// presentDue shows the picture whose sound plays now.
func (r *videoRx) presentDue() {
	if now := time.Now(); r.haveNewest && r.playbackIndex != nil && now.Sub(r.syncLogAt) >= time.Second {
		r.syncLogAt = now
		cur, ok := r.playbackIndex()
		logs.LogV("[av/sync] newest video - playback = %d ms (clock ok=%v), queued %d",
			mediaIndexDelta(r.newestIndex, cur)*int32(mediaTickDuration/time.Millisecond), ok, len(r.queue))
	}
	// Muting the peer (mediactrl) silences its sound only: its video goes
	// on, shown as it arrives once the audio clock stops.
	if len(r.queue) == 0 {
		return
	}
	if r.playbackIndex == nil {
		r.display(r.queue[len(r.queue)-1].frame)
		r.queue = r.queue[:0]
		return
	}
	current, ok := r.playbackIndex()
	now := time.Now()
	if ok && (!r.playbackSeen || current != r.lastPlayback) {
		r.playbackSeen = true
		r.lastPlayback = current
		r.lastPlaybackMove = now
	}
	// Without a running audio clock (peer mic muted, DTX silence, speaker
	// underrun) there is nothing to sync to: show the newest frame instead
	// of holding video until audio resumes.
	if !ok || now.Sub(r.lastPlaybackMove) > videoAudioClockStall ||
		mediaIndexDelta(r.queue[0].index, current) > videoMaxLeadTicks {
		r.display(r.queue[len(r.queue)-1].frame)
		r.queue = r.queue[:0]
		return
	}
	selected := -1
	for i := range r.queue {
		if mediaIndexDelta(current, r.queue[i].index) >= 0 {
			selected = i
		}
	}
	if selected < 0 {
		return
	}
	candidate := r.queue[selected]
	r.queue = append(r.queue[:0], r.queue[selected+1:]...)
	// Allow for network transit delay reported by the TCP ping, while
	// still dropping frames that are too old to be useful for sync.
	staleLimit := min(videoBaseStaleThreshold+callstate.PeerLatencySnapshot(), videoMaxStaleThreshold)
	staleTicks := int32((staleLimit + mediaTickDuration - 1) / mediaTickDuration)
	if mediaIndexDelta(current, candidate.index) <= staleTicks {
		r.display(candidate.frame)
	} else {
		r.loss.late(1) // arrived after its sound had played
	}
}

// drain decodes what is due and queues the picture for its time.
func (r *videoRx) drain(now time.Time) {
	changed, index := r.layers.drain(now)
	if !changed {
		return
	}
	tv := r.layers.picture()
	if tv == nil {
		return
	}
	r.newestIndex, r.haveNewest = index, true
	// A frame's bands come in datagrams of their own, decoded in separate
	// drains: each one updates its frame's picture in the queue rather
	// than queueing another. Otherwise a frame took a slot per band, the
	// queue held a fraction of a second instead of the span the sound runs
	// behind, and the frames for the sound were dropped (as lost) before
	// their time.
	for i := len(r.queue) - 1; i >= 0; i-- {
		if r.queue[i].index == index {
			r.queue[i].frame = tv
			return
		}
	}
	r.queue = append(r.queue, timedFrame{index: index, frame: tv})
	sort.Slice(r.queue, func(i, j int) bool {
		return mediaIndexDelta(r.queue[i].index, r.queue[j].index) < 0
	})
	// Frames wait here for the audio playback clock, which runs behind
	// arrival by the jitter buffer plus device latency, so the queue must
	// hold more than that span of frames.
	if len(r.queue) > videoMaxQueuedFrames {
		r.loss.late(len(r.queue) - videoMaxQueuedFrames)
		r.queue = r.queue[len(r.queue)-videoMaxQueuedFrames:]
		logs.LogV("[video/udp] drop stale queued frame")
	}
}

// packet takes a video datagram (media index, frame counter, frame).
func (r *videoRx) packet(pkt []byte) {
	if len(pkt) <= mediaIndexBytes+videoSeqBytes {
		return
	}
	index := uint16(pkt[0])<<8 | uint16(pkt[1])
	if !r.lastFrameAt.IsZero() && time.Since(r.lastFrameAt) >= time.Duration(mediaIndexHalf)*mediaTickDuration {
		r.queue = r.queue[:0]
	}
	now := time.Now()
	r.lastFrameAt = now
	seq := pkt[mediaIndexBytes]
	r.loss.observe(seq, now)
	r.loss.report(now)
	if err := r.layers.arrive(now, seq, index, pkt[mediaIndexBytes+videoSeqBytes:]); err != nil {
		logs.LogV("[video/udp] %v", err)
		return
	}
	r.drain(now)
}
