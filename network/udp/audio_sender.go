package udp

import (
	"github.com/svanichkin/saycore/core/callstate"
	"log"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/svanichkin/saycore/device"
	"github.com/svanichkin/saycore/ghost"
	"github.com/svanichkin/saycore/logs"
	"github.com/svanichkin/saycore/mediactrl"
)

const audioSendQueueFrames = 8 // at most 160 ms of encoded speech
const audioSendMaxAge = audioSendQueueFrames * audioFrameMillis * time.Millisecond

type audioDatagram struct {
	data     []byte
	addr     *net.UDPAddr
	queuedAt time.Time
}

// Capture/AEC/encoding never wait on the transport. The bounded encoded queue
// discards old speech under backpressure, preserving each packet's media time.
func startAudioSender(wg *sync.WaitGroup, pc net.PacketConn, stop func(),
	stopCh <-chan struct{}, getPeer func() *net.UDPAddr, enc audioEncoder, aec *audioEcho,
	frameSamples int, mediaEpoch time.Time, audioMicIn <-chan device.AudioCaptureFrame,
	voice *voiceMux,
) {
	if !useVoice || enc == nil || audioMicIn == nil {
		return
	}
	if aec != nil {
		var err error
		aec.trace, err = newAudioTrace(os.Getenv("SAY_AUDIO_TRACE"))
		if err != nil {
			log.Printf("[audio/trace] %v", err)
		}
	}
	packets := make(chan audioDatagram, audioSendQueueFrames)
	var dropped atomic.Uint64
	// Consecutive frames share a datagram, or ride in a video datagram
	// (see audioBundler, voiceMux).
	if voice == nil {
		voice = &voiceMux{}
	}
	tx := &voiceTx{pc: pc, stop: stop, stopCh: stopCh, bundle: voice, dropped: &dropped}
	wg.Add(2)
	go func() {
		defer wg.Done()
		device.AudioThread() // see device.AudioThread
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		last := time.Now()
		for {
			// A frame whose wait is over goes now, whatever woke us.
			if !tx.send(voice.due(time.Now())) {
				return
			}
			var flushC <-chan time.Time
			if dl := voice.pendingDeadline(); !dl.IsZero() {
				flushC = time.After(time.Until(dl))
			}
			select {
			case <-stopCh:
				return
			case <-flushC: // what is due goes at the loop's top
			case <-tick.C:
				// with the voice that went in video datagrams
				rate := float64(tx.bytes+voice.ridden.Swap(0)) / 1024 / time.Since(last).Seconds()
				logs.LogV("[voice/udp] tx: %d pkts, %.2f kB/s, %d stale/full-queue drops", tx.count, rate, dropped.Swap(0))
				callstate.UpdateTxAudioRate(rate)
				tx.bytes, tx.count, last = 0, 0, time.Now()
			case pkt, ok := <-packets:
				if !ok {
					tx.send(voice.take()) // the frames still waiting for a partner
					return
				}
				if !tx.packet(pkt) {
					return
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		device.AudioThread() // see device.AudioThread
		defer close(packets)
		if aec != nil && aec.trace != nil {
			defer aec.trace.close()
		}
		var pcmBuf []int16
		var pcmStartAt time.Time
		var expectedSample uint64
		var timelineValid bool
		need := frameSamples * audioChannels
		aecSamples := make([]int16, need)
		var mask *ghost.Mask // ghost mode's voice, made when first needed
		var peerDeaf bool    // the peer plays none of our sound (callstate.PeerHears)
		ghostSamples := make([]int16, need)
		encoded := make([]byte, maxAudioPacket)
		for {
			select {
			case <-stopCh:
				return
			case capture, ok := <-audioMicIn:
				if !ok {
					return
				}
				if len(capture.Samples) == 0 {
					continue
				}
				if !mediactrl.CaptureEnabled() {
					if aec != nil {
						aec.setCaptureEnabled(false)
					}
					pcmBuf = pcmBuf[:0]
					timelineValid = false
					continue
				}
				if aec != nil {
					aec.setCaptureEnabled(true)
				}
				if !timelineValid || capture.FirstSample != expectedSample {
					if timelineValid {
						logs.LogV("[voice/udp] capture discontinuity: expected sample %d, got %d", expectedSample, capture.FirstSample)
						if aec != nil {
							// Keep reference and microphone sample counts aligned across a drop.
							skipped := 0
							if capture.FirstSample > expectedSample {
								skipped = int(min(capture.FirstSample-expectedSample, uint64(audioSampleRate*2)))
							}
							aec.skipCapture(skipped + len(pcmBuf)/audioChannels)
						}
					}
					pcmBuf = pcmBuf[:0]
					pcmStartAt = capture.CapturedAt
					timelineValid = true
				}
				expectedSample = capture.FirstSample + uint64(len(capture.Samples)/audioChannels)
				pcmBuf = append(pcmBuf, capture.Samples...)
				for len(pcmBuf) >= need {
					chunk := pcmBuf[:need]
					pcm := chunk
					if aec != nil {
						if err := aec.capture(chunk, aecSamples); err != nil {
							log.Printf("[audio/aec] capture frame: %v", err)
						} else {
							pcm = aecSamples
						}
					}
					if GhostVoice() {
						// After the echo canceller (it needs the real
						// microphone), before the encoder: the peer never
						// gets our voice.
						if mask == nil {
							mask = ghost.NewMask(time.Now().UnixNano(), ghost.ChosenParams())
						}
						copy(ghostSamples, pcm)
						mask.Process(ghostSamples)
						pcm = ghostSamples
					}
					// None while the peer plays none of our sound
					// (protocol 20): as with the microphone off for it.
					addr := getPeer()
					if addr != nil && !callstate.PeerHears() {
						if !peerDeaf {
							peerDeaf = true
							log.Printf("[voice] the peer plays none of our sound: none sent")
						}
						addr = nil
					} else if addr != nil && peerDeaf {
						peerDeaf = false
						log.Printf("[voice] the peer plays our sound again")
					}
					if addr != nil {
						written, err := enc.EncodeFrame(pcm, encoded)
						if err != nil {
							log.Printf("[voice/udp] %s encode error: %v", audioCodec, err)
							if stop != nil {
								stop()
							}
							return
						}
						if written > 0 {
							header := encodeMediaHeader(mediaKindAudio, mediaIndex(mediaEpoch, pcmStartAt))
							data := make([]byte, mediaHeaderBytes+written)
							copy(data, header[:])
							copy(data[mediaHeaderBytes:], encoded[:written])
							pkt := audioDatagram{data: data, addr: addr, queuedAt: time.Now()}
							select {
							case packets <- pkt:
							default:
								// Full: the oldest goes (unless the sender
								// took one meanwhile); then there is room, this
								// goroutine the queue's only writer.
								select {
								case <-packets:
									dropped.Add(1)
								default:
								}
								packets <- pkt
							}
						}
					}
					pcmBuf = pcmBuf[need:]
					pcmStartAt = pcmStartAt.Add(time.Duration(frameSamples) * time.Second / audioSampleRate)
				}
			}
		}
	}()
}

// voiceTx sends the voice datagrams (startAudioSender's sending side).
type voiceTx struct {
	pc           net.PacketConn
	stop         func()
	stopCh       <-chan struct{}
	bundle       *voiceMux
	addr         *net.UDPAddr // the peer, as the newest frame went to
	bytes, count uint64       // sent since the rate's last log
	dropped      *atomic.Uint64
}

// send sends a datagram (nil, or no peer yet: nothing); false when the
// socket is closed: the session stops.
func (t *voiceTx) send(data []byte) bool {
	if data == nil || t.addr == nil {
		return true
	}
	n, err := t.pc.WriteTo(data, t.addr)
	if err != nil {
		if !isFatalSendError(err) {
			sendErrLog.report("voice", err)
			return true
		}
		log.Printf("[voice/udp] write error: %v", err)
		if t.stop != nil {
			t.stop()
		}
		return false
	}
	t.count++
	if n > mediaHeaderBytes {
		t.bytes += uint64(n - mediaHeaderBytes)
	}
	return true
}

// packet takes an encoded frame from the queue into the bundle, sending
// what is full; false: the sender stops.
func (t *voiceTx) packet(pkt audioDatagram) bool {
	if time.Since(pkt.queuedAt) > audioSendMaxAge {
		t.dropped.Add(1)
		return true
	}
	select {
	case <-t.stopCh:
		return false
	default:
	}
	_, index, _ := decodeMediaHeader(pkt.data) // the encoder's own header: always one
	t.addr = pkt.addr
	for _, data := range t.bundle.add(index, pkt.data[mediaHeaderBytes:], time.Now()) {
		if !t.send(data) {
			return false
		}
	}
	return true
}
