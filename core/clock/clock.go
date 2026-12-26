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
	"sync"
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
// exactly context.WithTimeout. On any other clock the context has its own Done
// channel and Err, so contexts derived from it see DeadlineExceeded too; the
// context's own Deadline reports no deadline (a time in c's domain means nothing
// to code comparing it with the wall clock), but a deadline of the parent stays
// visible. A parent that ends first is reported as itself. context.Cause of the
// returned context is its Err.
func WithTimeout(parent context.Context, c Clock, d time.Duration) (context.Context, context.CancelFunc) {
	if IsReal(c) {
		return context.WithTimeout(parent, d)
	}
	tc := &timeoutCtx{
		// WithoutCancel: values only, and no cancelCtx in the chain, so contexts
		// derived from tc watch tc's own Done and Err, not the parent's.
		vals: context.WithoutCancel(parent),
		pctx: parent,
		done: make(chan struct{}),
	}
	timer := c.AfterFunc(d, func() { tc.end(context.DeadlineExceeded) })
	stopParent := context.AfterFunc(parent, func() { tc.end(parent.Err()) })
	rel := func() {
		timer.Stop()
		stopParent()
	}
	tc.mu.Lock()
	tc.release = rel
	ended := tc.err != nil
	tc.mu.Unlock()
	if ended { // a callback already ran, before release was known
		rel()
	}
	return tc, func() { tc.end(context.Canceled) }
}

type timeoutCtx struct {
	vals    context.Context // the parent without its cancellation
	pctx    context.Context
	done    chan struct{}
	release func()

	mu  sync.Mutex
	err error
}

// end finishes the context with err, once.
func (t *timeoutCtx) end(err error) {
	t.mu.Lock()
	if t.err != nil {
		t.mu.Unlock()
		return
	}
	t.err = err
	close(t.done)
	rel := t.release
	t.mu.Unlock()
	if rel != nil {
		rel()
	}
}

func (t *timeoutCtx) Done() <-chan struct{} { return t.done }

func (t *timeoutCtx) Err() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

func (t *timeoutCtx) Value(k any) any { return t.vals.Value(k) }

func (t *timeoutCtx) Deadline() (time.Time, bool) { return t.pctx.Deadline() }
