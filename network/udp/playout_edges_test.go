package udp

import (
	"errors"
	"testing"
	"time"

	"github.com/svanichkin/saycore/device"
)

// brokenDecoder decodes and conceals nothing.
type brokenDecoder struct{}

func (brokenDecoder) DecodeFrame([]byte, []int16) (int, error) { return 0, errors.New("broken") }
func (brokenDecoder) Conceal([]int16) (int, error)             { return 0, errors.New("broken") }
func (brokenDecoder) IsDTXFrame([]byte) bool                   { return false }

func newTestPlayout(dec audioDecoder) (*audioPlayout, *device.PlaybackQueue) {
	q := device.NewPlaybackQueue(audioBufferMaxFrames)
	return newAudioPlayout(dec, 160, q), q
}

func TestPlayoutEdges(t *testing.T) {
	now := time.Now()
	tick := func(k int) uint16 { return uint16(k * audioFrameTicks) }

	// half a cycle of the index without media: started anew
	p, _ := newTestPlayout(fakeDecoder{frame: 160})
	p.onPacket(tick(1), []byte{1}, now)
	p.onPacket(tick(2), []byte{2}, now.Add(time.Hour))
	if len(p.pre) != 1 {
		t.Fatal("not started anew after a long silence")
	}
	// a long outage: restart at the live edge
	p.onPacket(tick(200), []byte{3}, now.Add(time.Hour))
	if p.nextIndex != tick(201) || len(p.pre) != 1 {
		t.Fatal("not restarted at the live edge")
	}
	// a duplicate waiting: kept once
	p.pending = append(p.pending[:0], queuedPacket{index: tick(205)})
	p.insert(queuedPacket{index: tick(205)})
	if len(p.pending) != 1 {
		t.Fatal("a duplicate queued")
	}
	// a packet whose slot was concealed meanwhile: dropped
	p.pending = append(p.pending[:0], queuedPacket{index: p.nextIndex - tick(3)})
	p.pump(now.Add(time.Hour))
	if len(p.pending) != 0 {
		t.Fatal("a stale packet kept")
	}

	// a decoder that fails: concealed, then silence; the budget spent
	p, q := newTestPlayout(brokenDecoder{})
	p.started, p.ready = true, true
	p.decode([]byte{1})
	p.concealed = audioMaxConsecutivePLCs
	if p.conceal() {
		t.Fatal("concealed past the budget")
	}
	want := p.nextIndex + tick(5)
	p.pending = append(p.pending[:0], queuedPacket{index: want})
	q.Clear()
	p.pump(now)
	if p.nextIndex != want {
		t.Fatal("not on at the waiting packet")
	}
	// the peer stopped: nothing to conceal, the queue empty: primed again
	p.pending, p.ready = p.pending[:0], true
	q.Clear()
	p.onTickAt(now)
	if p.ready {
		t.Fatal("not primed again")
	}

	// late packets: none taken while priming; with the lead at its most
	// and newer audio queued, nothing
	p, _ = newTestPlayout(brokenDecoder{})
	p.onLate(now, 0, []byte{1})
	p.ready, p.lead, p.baseLead = true, audioLeadAdaptMaxFrames, audioLeadAdaptMaxFrames
	p.onLate(now, p.nextIndex+tick(9), []byte{1})
	p.lead = 1
	p.onLate(now, p.nextIndex+tick(9), []byte{1}) // the lead raised by silence: the decoder's concealment fails

	// priming past its deadline: the slot is due
	p, _ = newTestPlayout(fakeDecoder{frame: 160})
	p.primeDeadline = now.Add(-time.Second)
	if !p.slotDue(now) {
		t.Fatal("a slot past the priming deadline not due")
	}

	// a backlog over the most: trimmed
	p, q = newTestPlayout(fakeDecoder{frame: 160})
	p.ready = true
	for range audioQueueMaxFrames + 8 {
		q.Push(device.PlaybackFrame{Samples: make([]int16, 160), MediaSamples: 160})
	}
	p.push(make([]int16, 160))
	if q.QueuedSamples() > p.maxQueued {
		t.Fatal("the backlog not trimmed")
	}
}
