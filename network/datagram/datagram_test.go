package datagram

import (
	"bytes"
	"testing"
)

func TestHeaderRoundTrip(t *testing.T) {
	for _, kind := range []byte{KindVoice, KindVideo} {
		for _, idx := range []uint16{0, 1, 0x1234, IndexMask} {
			h := Header(kind, idx)
			k, i, ok := ParseHeader(h[:])
			if !ok || k != kind || i != idx {
				t.Fatalf("kind %d index %d → %d %d %v", kind, idx, k, i, ok)
			}
		}
	}
}

func TestDeltaAdvanceWrap(t *testing.T) {
	if d := Delta(2, IndexMask-2); d != 5 {
		t.Fatalf("delta across the wrap = %d, want 5", d)
	}
	if d := Delta(IndexMask-2, 2); d != -5 {
		t.Fatalf("delta back across the wrap = %d, want -5", d)
	}
	if a := Advance(IndexMask-1, FrameTicks); a != 3 {
		t.Fatalf("advance across the wrap = %d, want 3", a)
	}
}

func TestVoiceFromBothKinds(t *testing.T) {
	frames := [][]byte{{1, 2, 3}, {4}, {5, 6}}
	d := AppendVoice(nil, 77, frames)
	first, got, ok := Voice(d)
	if !ok || first != 77 || len(got) != 3 || !bytes.Equal(got[2], frames[2]) {
		t.Fatalf("voice datagram: %d %v %v", first, got, ok)
	}

	h := Header(KindVideo, 500)
	v := AppendVideoHead(append([]byte(nil), h[:]...), 9, 90, frames[:2])
	v = append(v, 0xAA, 0xBB) // the picture
	first, got, ok = Voice(v)
	if !ok || first != 90 || len(got) != 2 || !bytes.Equal(got[0], frames[0]) {
		t.Fatalf("video datagram's voice: %d %v %v", first, got, ok)
	}

	plain := AppendVideoHead(append([]byte(nil), h[:]...), 9, 0, nil)
	if _, _, ok := Voice(append(plain, 1)); ok {
		t.Fatal("voice found in a video datagram without any")
	}
	for _, bad := range [][]byte{nil, {0}, {0, 1}, {0, 1, 0}, {0, 1, 9, 1}} {
		if _, _, ok := Voice(bad); ok {
			t.Fatalf("malformed %v accepted", bad)
		}
	}
}
