package output

import (
	"sync"
	"time"

	"github.com/k4zunoko/rollcue/internal/diag"
)

// Compare each stream's unwrapped PTS progression to monotonic time from
// its first forwarded PES in this segment. Do not charge startup to drift.
type clock struct {
	first      time.Time
	base, last int64
}

func (c *clock) observe(now time.Time, pts int64) {
	if c.first.IsZero() {
		c.first, c.base = now, pts
	}
	c.last = pts
}

func (c clock) timing(now time.Time) *diag.Timing {
	if c.first.IsZero() {
		return nil
	}
	return &diag.Timing{PTS: c.last / 90, Lag: now.Sub(c.first).Milliseconds() - (c.last-c.base)/90}
}

// The timer is independent of relay writes so even a stalled pipe or pacer
// leaves samples. Never hold mu across a blocking write.
type meter struct {
	mu                      sync.Mutex
	window, last, writing   time.Time
	bytes, maxGap, maxWrite int64
	video, audio            clock
	stop                    func()
}

func newMeter(log *diag.Log, session int64, track diag.Track) *meter {
	now := time.Now()
	m := &meter{window: now, last: now}
	quit, done := make(chan struct{}), make(chan struct{})
	m.stop = func() { close(quit); <-done }
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			final := false
			select {
			case <-tick.C:
			case <-quit:
				final = true
			}
			m.mu.Lock()
			sample := m.sample(time.Now())
			m.mu.Unlock()
			log.Record(diag.Event{Event: "pace", Session: session, Track: track, Pace: sample})
			if final {
				return
			}
		}
	}()
	return m
}

func (m *meter) sample(now time.Time) *diag.Pace {
	ms := now.Sub(m.window).Milliseconds()
	wait := m.maxWrite
	if !m.writing.IsZero() {
		wait = max(wait, now.Sub(m.writing).Milliseconds())
	}
	p := &diag.Pace{
		WindowMS: ms, TSKbps: m.bytes * 8 / max(ms, 1),
		MaxWriteMS: wait, MaxGapMS: max(m.maxGap, now.Sub(m.last).Milliseconds()),
		Video: m.video.timing(now), Audio: m.audio.timing(now),
	}
	m.window, m.bytes, m.maxWrite, m.maxGap = now, 0, 0, 0
	return p
}

func (m *meter) begin() {
	m.mu.Lock()
	m.writing = time.Now()
	m.mu.Unlock()
}

func (m *meter) sent(n int, video, audio int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.bytes += int64(n)
	m.maxWrite = max(m.maxWrite, now.Sub(m.writing).Milliseconds())
	m.maxGap = max(m.maxGap, now.Sub(m.last).Milliseconds())
	m.last, m.writing = now, time.Time{}
	if video >= 0 {
		m.video.observe(now, video)
	}
	if audio >= 0 {
		m.audio.observe(now, audio)
	}
}
