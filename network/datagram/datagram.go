// Package datagram is the format of a call's media datagrams: what network/udp
// sends and receives, and what a service (package gate) speaks without
// Say's devices. It has no dependencies, so a server can use it.
//
// Every datagram starts with a 2-byte media header: the kind in the top
// bit (KindVoice, KindVideo) and a 15-bit media index, the sender's clock
// in ticks of Tick (4 ms) since its call began, wrapping. What follows:
//
// Voice (protocol 4), a bundle of consecutive 20 ms frames:
//
//	count  1 byte, the number of frames (1..BundleMax)
//	lens   count-1 uvarints, the length of every frame but the last
//	frames the frames; frame k has media index first + k*FrameTicks
//
// Video (protocol 4):
//
//	seq    1 byte, the frame counter (loss detection)
//	flags  1 byte; FlagVoice: voice frames follow
//	voice  if FlagVoice: the first voice frame's media index (2 bytes,
//	       big endian), the bundle's length (uvarint), the bundle (as in a
//	       voice datagram)
//	video  the rest: the encoded frame
package datagram

import (
	"encoding/binary"
	"errors"
	"time"
)

const (
	KindVoice byte = 0
	KindVideo byte = 1

	HeaderBytes        = 2 // packed kind and 15-bit media index
	IndexMask   uint16 = 0x7fff
	IndexHalf   uint16 = 0x4000
	Tick               = 4 * time.Millisecond // one media index step
	FrameTicks         = 5                    // a 20 ms voice frame in ticks
	BundleMax          = 8                    // the most frames a receiver accepts in one datagram
	FlagsBytes         = 1                    // a video datagram's flags
	FlagVoice          = 1                    // the video datagram carries voice frames
)

// Index maps local monotonic time onto the media timeline that began at
// epoch. It wraps at 15 bits; modular deltas are unambiguous for differences
// shorter than half the 131.072 second cycle.
func Index(epoch, at time.Time) uint16 {
	if at.IsZero() {
		at = time.Now()
	}
	elapsed := at.Sub(epoch)
	if elapsed <= 0 {
		return 0
	}
	return uint16(elapsed/Tick) & IndexMask
}

// Header is the media header of a datagram of kind with media index index.
func Header(kind byte, index uint16) [HeaderBytes]byte {
	return [HeaderBytes]byte{
		(kind&1)<<7 | byte((index&IndexMask)>>8),
		byte(index),
	}
}

// ParseHeader reads the media header at the start of b.
func ParseHeader(b []byte) (kind byte, index uint16, ok bool) {
	if len(b) < HeaderBytes {
		return 0, 0, false
	}
	kind = b[0] >> 7
	index = (uint16(b[0]&0x7f)<<8 | uint16(b[1])) & IndexMask
	return kind, index, true
}

// Delta is newer - older on the wrapping timeline.
func Delta(newer, older uint16) int32 {
	delta := (newer - older) & IndexMask
	if delta >= IndexHalf {
		return int32(delta) - int32(IndexMask+1)
	}
	return int32(delta)
}

// Advance moves index by ticks on the wrapping timeline.
func Advance(index uint16, ticks int32) uint16 {
	return uint16((int32(index) + ticks) & int32(IndexMask))
}

// AppendBundle appends the bundle payload of frames (at least one).
func AppendBundle(dst []byte, frames [][]byte) []byte {
	dst = append(dst, byte(len(frames)))
	for _, f := range frames[:len(frames)-1] {
		dst = binary.AppendUvarint(dst, uint64(len(f)))
	}
	for _, f := range frames {
		dst = append(dst, f...)
	}
	return dst
}

var errBundle = errors.New("malformed voice bundle")

// SplitBundle returns the frames of a bundle payload. They alias p.
func SplitBundle(p []byte) ([][]byte, error) {
	if len(p) < 2 {
		return nil, errBundle
	}
	count := int(p[0])
	if count < 1 || count > BundleMax {
		return nil, errBundle
	}
	p = p[1:]
	var lens [BundleMax]int
	for k := 0; k < count-1; k++ {
		n, w := binary.Uvarint(p)
		if w <= 0 || n == 0 || n > uint64(len(p)) {
			return nil, errBundle
		}
		lens[k] = int(n)
		p = p[w:]
	}
	frames := make([][]byte, 0, count)
	for k := 0; k < count-1; k++ {
		if lens[k] >= len(p) { // the last frame needs at least a byte too
			return nil, errBundle
		}
		frames = append(frames, p[:lens[k]])
		p = p[lens[k]:]
	}
	// The last frame is the rest: a byte at least (one frame: the payload
	// had two bytes; more: each length above left a byte after it).
	return append(frames, p), nil
}

// AppendVoice appends a whole voice datagram: header and bundle.
func AppendVoice(dst []byte, first uint16, frames [][]byte) []byte {
	h := Header(KindVoice, first)
	return AppendBundle(append(dst, h[:]...), frames)
}

// AppendVideoHead appends a video datagram's seq, flags and voice part.
func AppendVideoHead(dst []byte, seq byte, voiceFirst uint16, voice [][]byte) []byte {
	if len(voice) == 0 {
		return append(dst, seq, 0)
	}
	dst = append(dst, seq, FlagVoice, byte(voiceFirst>>8), byte(voiceFirst))
	bundle := AppendBundle(nil, voice)
	dst = binary.AppendUvarint(dst, uint64(len(bundle)))
	return append(dst, bundle...)
}

var errVideoHead = errors.New("malformed video datagram")

// SplitVideoHead parses what follows a video datagram's media header: the
// frame counter, the voice frames it carries (if any) and the video payload.
// Everything returned aliases p.
func SplitVideoHead(p []byte) (seq byte, voiceFirst uint16, voice [][]byte, video []byte, err error) {
	if len(p) < 1+FlagsBytes {
		return 0, 0, nil, nil, errVideoHead
	}
	seq, flags, p := p[0], p[1], p[2:]
	if flags&^FlagVoice != 0 {
		return 0, 0, nil, nil, errVideoHead
	}
	if flags&FlagVoice != 0 {
		if len(p) < 2 {
			return 0, 0, nil, nil, errVideoHead
		}
		voiceFirst, p = uint16(p[0])<<8|uint16(p[1]), p[2:]
		n, w := binary.Uvarint(p)
		if w <= 0 || n > uint64(len(p)-w) {
			return 0, 0, nil, nil, errVideoHead
		}
		if voice, err = SplitBundle(p[w : w+int(n)]); err != nil {
			return 0, 0, nil, nil, err
		}
		p = p[w+int(n):]
	}
	return seq, voiceFirst & IndexMask, voice, p, nil
}

// Voice returns the voice frames a datagram carries, voice or video, and
// the media index of the first; ok is false for a malformed datagram or one
// without voice. The frames alias d.
func Voice(d []byte) (first uint16, frames [][]byte, ok bool) {
	kind, index, ok := ParseHeader(d)
	if !ok || len(d) < HeaderBytes+1 {
		return 0, nil, false
	}
	p := d[HeaderBytes:]
	var err error
	switch kind {
	case KindVoice:
		first = index
		frames, err = SplitBundle(p)
	default:
		_, first, frames, _, err = SplitVideoHead(p)
	}
	if err != nil || len(frames) == 0 {
		return 0, nil, false
	}
	return first, frames, true
}
