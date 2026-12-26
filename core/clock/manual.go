package clock

import (
	"sync"
	"time"
)

// Manual is a Clock whose time only moves when Advance or Set is called. It is
// for tests and for simulators that step time themselves. Timers fire in
// deadline order as time passes them; AfterFunc callbacks run in their own
// goroutine, as with the standard library, so a test that needs a callback's
// effect waits for it the same way it would on the wall clock.
type Manual struct {
	mu     sync.Mutex
	now    time.Time
	timers []*manualTimer
	seq    uint64
}

// NewManual returns a Manual clock reading start. A zero start is the Unix
// epoch.
func NewManual(start time.Time) *Manual {
	if start.IsZero() {
		start = time.Unix(0, 0).UTC()
	}
	return &Manual{now: start}
}

// Now is the clock's current time.
func (m *Manual) Now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.now
}

// Set moves the clock to t, firing every timer that falls due. Moving time
// backwards fires nothing.
func (m *Manual) Set(t time.Time) {
	m.mu.Lock()
	d := t.Sub(m.now)
	m.mu.Unlock()
	if d < 0 {
		m.mu.Lock()
		m.now = t
		m.mu.Unlock()
		return
	}
	m.Advance(d)
}

// Advance moves the clock forward by d. Timers due within the step fire one by
// one in deadline order, and the clock reads each timer's deadline while it
// fires, so a ticker ticks d/period times. Ticker channels hold one tick, like
// the standard library's, so a receiver that is not draining misses ticks.
func (m *Manual) Advance(d time.Duration) {
	m.mu.Lock()
	target := m.now.Add(d)
	for {
		t := m.nextDueLocked(target)
		if t == nil {
			break
		}
		if t.when.After(m.now) {
			m.now = t.when
		}
		m.fireLocked(t)
	}
	m.now = target
	m.mu.Unlock()
}

// Pending is the number of armed timers and tickers, for tests that wait until
// a component has set its timer before advancing.
func (m *Manual) Pending() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.timers)
}

// NextDeadline is the earliest armed deadline, or false when nothing is armed.
func (m *Manual) NextDeadline() (time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.timers) == 0 {
		return time.Time{}, false
	}
	e := m.timers[0].when
	for _, t := range m.timers[1:] {
		if t.when.Before(e) {
			e = t.when
		}
	}
	return e, true
}

func (m *Manual) nextDueLocked(limit time.Time) *manualTimer {
	var best *manualTimer
	for _, t := range m.timers {
		if t.when.After(limit) {
			continue
		}
		if best == nil || t.when.Before(best.when) || (t.when.Equal(best.when) && t.seq < best.seq) {
			best = t
		}
	}
	return best
}

// fireLocked fires t. m.mu is held on entry and on return; it is released
// around nothing, because callbacks only start goroutines or do a non-blocking
// channel send.
func (m *Manual) fireLocked(t *manualTimer) {
	switch {
	case t.period > 0:
		tick := t.when
		t.when = t.when.Add(t.period)
		t.seq = m.nextSeq()
		select {
		case t.ch <- tick:
		default:
		}
	default:
		m.removeLocked(t)
		if t.fn != nil {
			go t.fn()
			return
		}
		select {
		case t.ch <- t.when:
		default:
		}
	}
}

func (m *Manual) nextSeq() uint64 { m.seq++; return m.seq }

func (m *Manual) removeLocked(t *manualTimer) bool {
	for j, x := range m.timers {
		if x == t {
			m.timers = append(m.timers[:j], m.timers[j+1:]...)
			return true
		}
	}
	return false
}

func (m *Manual) arm(d time.Duration, period time.Duration, fn func(), ch chan time.Time) *manualTimer {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := &manualTimer{m: m, when: m.now.Add(d), period: period, fn: fn, ch: ch, seq: m.nextSeq()}
	m.timers = append(m.timers, t)
	return t
}

// AfterFunc implements Clock.
func (m *Manual) AfterFunc(d time.Duration, f func()) Timer { return m.arm(d, 0, f, nil) }

// NewTimer implements Clock.
func (m *Manual) NewTimer(d time.Duration) ChanTimer {
	return m.arm(d, 0, nil, make(chan time.Time, 1))
}

// NewTicker implements Clock. d must be positive.
func (m *Manual) NewTicker(d time.Duration) Ticker {
	if d <= 0 {
		panic("clock: non-positive interval for NewTicker")
	}
	return manualTicker{m.arm(d, d, nil, make(chan time.Time, 1))}
}

type manualTicker struct{ t *manualTimer }

func (k manualTicker) C() <-chan time.Time { return k.t.ch }
func (k manualTicker) Stop()               { k.t.Stop() }

type manualTimer struct {
	m      *Manual
	when   time.Time
	period time.Duration
	fn     func()
	ch     chan time.Time
	seq    uint64
}

func (t *manualTimer) C() <-chan time.Time { return t.ch }

func (t *manualTimer) Stop() bool {
	t.m.mu.Lock()
	defer t.m.mu.Unlock()
	return t.m.removeLocked(t)
}

func (t *manualTimer) Reset(d time.Duration) bool {
	t.m.mu.Lock()
	defer t.m.mu.Unlock()
	was := t.m.removeLocked(t)
	t.when = t.m.now.Add(d)
	t.seq = t.m.nextSeq()
	t.m.timers = append(t.m.timers, t)
	return was
}
