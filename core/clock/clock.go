// Package clock is the time source gocpp's timers and timestamps can run on.
//
// Everything in gocpp that is a protocol-level duration (call timeouts, the
// read-idle watchdog, WebSocket ping pacing, Heartbeat intervals, reconnect
// back-off, inbound rate limits) and every timestamp it puts into a message
// takes a Clock. The default is Real, which is the standard library's time, so
// a program that never sets a clock behaves exactly as before. A simulator
// substitutes its own Clock (or Manual in tests) to run a station fleet and a
// CSMS faster than real time, or at a different simulated date.
//
// See docs/simulated-time.md for what follows the clock and what stays on the
// wall clock.
package clock

import (
	"context"
	"time"
)

// Clock is a source of time and timers.
type Clock interface {
	// Now is the current time.
	Now() time.Time
	// AfterFunc waits for d on this clock and then calls f in its own
	// goroutine, like time.AfterFunc.
	AfterFunc(d time.Duration, f func()) Timer
	// NewTimer creates a timer whose channel receives the time once, like
	// time.NewTimer.
	NewTimer(d time.Duration) ChanTimer
	// NewTicker creates a ticker, like time.NewTicker. d must be positive.
	NewTicker(d time.Duration) Ticker
}

// Timer is a stoppable, resettable timer, like *time.Timer without its channel.
type Timer interface {
	// Stop prevents the timer from firing; it reports whether it was still
	// pending.
	Stop() bool
	// Reset re-arms the timer to fire after d; it reports whether the timer
	// was still pending.
	Reset(d time.Duration) bool
}

// ChanTimer is a Timer with a channel.
type ChanTimer interface {
	Timer
	// C receives the time when the timer fires.
	C() <-chan time.Time
}

// Ticker delivers ticks on a channel, like *time.Ticker.
type Ticker interface {
	// C receives the time of each tick; a slow receiver drops ticks.
	C() <-chan time.Time
	// Stop turns the ticker off.
	Stop()
}

// Real is the wall clock: the standard library's time package.
func Real() Clock { return realClock{} }

// Or returns c, or Real when c is nil. Components call it once where they
// read their option, so a nil Clock always means "wall time".
func Or(c Clock) Clock {
	if c == nil {
		return realClock{}
	}
	return c
}

// IsReal reports whether c is the wall clock (nil counts as real).
func IsReal(c Clock) bool {
	if c == nil {
		return true
	}
	_, ok := c.(realClock)
	return ok
}

// Since is c.Now().Sub(t).
func Since(c Clock, t time.Time) time.Duration { return c.Now().Sub(t) }

// After waits for d on c and then sends the time, like time.After. The timer is
// not stoppable; use NewTimer in a loop.
func After(c Clock, d time.Duration) <-chan time.Time { return c.NewTimer(d).C() }

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) AfterFunc(d time.Duration, f func()) Timer {
	return time.AfterFunc(d, f)
}

func (realClock) NewTimer(d time.Duration) ChanTimer {
	return realChanTimer{time.NewTimer(d)}
}

func (realClock) NewTicker(d time.Duration) Ticker { return realTicker{time.NewTicker(d)} }

type realChanTimer struct{ t *time.Timer }

func (r realChanTimer) Stop() bool                 { return r.t.Stop() }
func (r realChanTimer) Reset(d time.Duration) bool { return r.t.Reset(d) }
func (r realChanTimer) C() <-chan time.Time        { return r.t.C }

type realTicker struct{ t *time.Ticker }

func (r realTicker) Stop()               { r.t.Stop() }
func (r realTicker) C() <-chan time.Time { return r.t.C }

// WithTimeout is context.WithTimeout on clock c: the returned context ends with
// context.DeadlineExceeded once d has elapsed on c. On the real clock it is
// exactly context.WithTimeout. On any other clock the context's Deadline
// reports no deadline, because a deadline in c's time is meaningless to code
// comparing it with the wall clock.
func WithTimeout(parent context.Context, c Clock, d time.Duration) (context.Context, context.CancelFunc) {
	if IsReal(c) {
		return context.WithTimeout(parent, d)
	}
	inner, cancel := context.WithCancelCause(parent)
	tc := &timeoutCtx{Context: inner}
	timer := c.AfterFunc(d, func() { cancel(context.DeadlineExceeded) })
	return tc, func() {
		timer.Stop()
		cancel(context.Canceled)
	}
}

type timeoutCtx struct{ context.Context }

// Err reports DeadlineExceeded (not Canceled) when the clock timer ended it.
func (t *timeoutCtx) Err() error {
	err := t.Context.Err()
	if err != nil && context.Cause(t.Context) == context.DeadlineExceeded { //nolint:errorlint // cause identity
		return context.DeadlineExceeded
	}
	return err
}

func (t *timeoutCtx) Deadline() (time.Time, bool) { return t.Context.Deadline() }
