package udp

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/svanichkin/saycore/network/datagram"
)

// Voice bundles (protocol 4; the format: package datagram). Over Yggdrasil every datagram costs about 300
// bytes on the wire whatever it carries, and a 20 ms speech frame is ~13
// bytes: one frame per datagram spent 95% of the voice traffic on headers.
// Consecutive frames now share a datagram. Its payload, after the media
// header (which carries the first frame's media index), is:
//
//	count  1 byte, the number of frames (1..audioBundleMax)
//	lens   count-1 uvarints, the length of every frame but the last
//	frames the frames; frame k has media index first + k*audioFrameTicks
//
// A sender holds a frame for at most audioBundleWait waiting for the next:
// in DTX silence frames come alone and go out after that wait. A video
// datagram leaving meanwhile takes the waiting frame along (see
// appendVideoHead), which saves the voice datagram and the rest of the wait.

const (
	// audioBundleFrames is how many frames a bundle holds: 2 is 40 ms of
	// speech per datagram.
	audioBundleFrames = 2
	// audioBundleWait is how long the first frame waits for the rest: the
	// frames in between plus half a frame, since the next one arrives about
	// a frame later, a few ms either way. 30 ms for 2 frames.
	audioBundleWait = ((audioBundleFrames-1)*audioFrameMillis + audioFrameMillis/2) * time.Millisecond
	// audioBundleMax is the most frames a receiver accepts in one datagram.
	audioBundleMax = datagram.BundleMax
)

// appendAudioBundle appends the bundle payload of frames (at least one).
func appendAudioBundle(dst []byte, frames [][]byte) []byte { return datagram.AppendBundle(dst, frames) }

// splitAudioBundle returns the frames of a bundle payload. They alias p.
func splitAudioBundle(p []byte) ([][]byte, error) { return datagram.SplitBundle(p) }

// audioBundler gathers consecutive encoded frames into bundles.
type audioBundler struct {
	frames   [][]byte
	first    uint16 // media index of frames[0]
	deadline time.Time
}

// add appends a frame with media index index. It returns the bundles
// (header + payload) to send now: the pending one if the frame does not
// continue it, and the new one once it is full. A full bundle goes out at
// once: every ms a voice frame waits is a ms less for the receiver's jitter
// buffer, and frames that arrive after their turn are lost.
func (b *audioBundler) add(index uint16, frame []byte, now time.Time) (flush [][]byte) {
	if len(b.frames) > 0 && index != advanceMediaIndex(b.first, int32(len(b.frames))*audioFrameTicks) {
		flush = append(flush, b.take())
	}
	if len(b.frames) == 0 {
		b.first = index
		b.deadline = now.Add(audioBundleWait)
	}
	b.frames = append(b.frames, frame)
	if len(b.frames) >= audioBundleFrames {
		flush = append(flush, b.take())
	}
	return flush
}

// takeFrames empties the bundler and returns its frames and the first one's
// media index (ok false: nothing pending).
func (b *audioBundler) takeFrames() (first uint16, frames [][]byte, ok bool) {
	if len(b.frames) == 0 {
		return 0, nil, false
	}
	first, frames = b.first, append([][]byte(nil), b.frames...)
	b.frames = b.frames[:0]
	return first, frames, true
}

// voiceMux is the voice bundler shared by a session's voice sender, which
// fills it and sends due bundles, and its video sender, which takes the
// waiting frames along in its datagrams.
type voiceMux struct {
	mu     sync.Mutex
	b      audioBundler
	ridden atomic.Uint64 // bytes of voice that went in video datagrams, for the voice's rate
}

func (m *voiceMux) add(index uint16, frame []byte, now time.Time) [][]byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.b.add(index, frame, now)
}

func (m *voiceMux) due(now time.Time) []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.b.due(now)
}

func (m *voiceMux) take() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.b.take()
}

func (m *voiceMux) pendingDeadline() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.b.pendingDeadline()
}

// rode notes n bytes of voice gone in a video datagram (its index, length
// and bundle), counted in the voice's rate, not the video's.
func (m *voiceMux) rode(n int) {
	if m != nil && n > 0 {
		m.ridden.Add(uint64(n))
	}
}

// takeFrames hands the waiting frames to a video datagram.
func (m *voiceMux) takeFrames() (first uint16, frames [][]byte, ok bool) {
	if m == nil {
		return 0, nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.b.takeFrames()
}

// Video datagrams (protocol 4), after the media header:
//
//	seq    1 byte, the frame counter (loss detection)
//	flags  1 byte; videoFlagVoice: voice frames follow
//	voice  if videoFlagVoice: the first voice frame's media index (2 bytes,
//	       big endian), the bundle's length (uvarint), the bundle (as in a
//	       voice datagram)
//	video  the rest: the encoded frame
const videoFlagsBytes = datagram.FlagsBytes

// appendVideoHead appends a video datagram's seq, flags and voice part.
func appendVideoHead(dst []byte, seq byte, voiceFirst uint16, voice [][]byte) []byte {
	return datagram.AppendVideoHead(dst, seq, voiceFirst, voice)
}

// splitVideoHead parses what follows a video datagram's media header: the
// frame counter, the voice frames it carries (if any) and the video payload.
// Everything returned aliases p.
func splitVideoHead(p []byte) (seq byte, voiceFirst uint16, voice [][]byte, video []byte, err error) {
	return datagram.SplitVideoHead(p)
}

// due returns the pending bundle if it has waited long enough.
func (b *audioBundler) due(now time.Time) []byte {
	if len(b.frames) == 0 || now.Before(b.deadline) {
		return nil
	}
	return b.take()
}

// take returns the pending frames as a datagram and empties the bundler.
func (b *audioBundler) take() []byte {
	if len(b.frames) == 0 {
		return nil
	}
	header := encodeMediaHeader(mediaKindAudio, b.first)
	out := appendAudioBundle(append([]byte(nil), header[:]...), b.frames)
	b.frames = b.frames[:0]
	return out
}

// pendingDeadline reports when the oldest pending frame must go out (zero:
// nothing pending).
func (b *audioBundler) pendingDeadline() time.Time {
	if len(b.frames) == 0 {
		return time.Time{}
	}
	return b.deadline
}
