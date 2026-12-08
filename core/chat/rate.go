package chat

import "time"

// transferRate measures the current transfer speed over the last couple of
// seconds, so it follows changes but does not jump with every chunk.
type transferRate struct {
	samples []rateSample
}

type rateSample struct {
	at   time.Time
	sent int64
}

const transferRateWindow = 2 * time.Second

func (r *transferRate) reset() { r.samples = r.samples[:0] }

// observe records progress and returns the speed in bytes per second (0
// until there is a span to measure).
func (r *transferRate) observe(sent int64, now time.Time) float64 {
	if n := len(r.samples); n > 0 && sent < r.samples[n-1].sent {
		r.reset() // a new transfer
	}
	r.samples = append(r.samples, rateSample{at: now, sent: sent})
	cut := 0
	for cut < len(r.samples)-2 && now.Sub(r.samples[cut+1].at) >= transferRateWindow {
		cut++
	}
	r.samples = r.samples[cut:]
	first := r.samples[0]
	span := now.Sub(first.at)
	if span < 100*time.Millisecond {
		return 0
	}
	return float64(sent-first.sent) / span.Seconds()
}
