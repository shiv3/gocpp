package cp

import (
	"math/rand/v2"
	"sync/atomic"
	"time"

	"github.com/cenkalti/backoff/v4"
)

// RetryBackOff is the reconnect schedule of OCPP 2.0.1 Part 4 §5.4, expressed
// with the OCPPCommCtrlr variables of §8.1-8.3 (OCPP-J 1.6 has the same
// variables in the 1.6 security whitepaper's reconnect section):
//
//   - the first attempt waits WaitMinimum (RetryBackOffWaitMinimum) plus a
//     random value of at most RandomRange (RetryBackOffRandomRange);
//   - after every failed attempt the wait doubles, at most RepeatTimes
//     (RetryBackOffRepeatTimes) times, with a new random part each time;
//   - after RepeatTimes doublings the wait stays the same;
//   - a successful connection resets it to WaitMinimum.
//
// The random part is not doubled: each attempt waits
// WaitMinimum*2^min(n, RepeatTimes) + rand[0, RandomRange] for the n-th
// failure in a row (n from 0).
type RetryBackOff struct {
	WaitMinimum time.Duration
	RandomRange time.Duration
	RepeatTimes int
}

// maxRetryShift bounds the doubling so the wait cannot overflow.
const maxRetryShift = 30

// delay is the wait before attempt n (0-based) with the random part jitter.
func (b RetryBackOff) delay(n int, jitter time.Duration) time.Duration {
	shift := min(n, max(b.RepeatTimes, 0), maxRetryShift)
	base := max(b.WaitMinimum, 0)
	for i := 0; i < shift; i++ {
		if base > time.Duration(1<<62)/2 {
			break
		}
		base *= 2
	}
	return base + jitter
}

func (b RetryBackOff) jitter() time.Duration {
	if b.RandomRange <= 0 {
		return 0
	}
	return time.Duration(rand.Int64N(int64(b.RandomRange) + 1)) //nolint:gosec // jitter, not security
}

// retrySchedule implements backoff.BackOff over the client's current
// RetryBackOff, so SetRetryBackOff applies from the next attempt.
type retrySchedule struct {
	cfg *atomic.Pointer[RetryBackOff]
	n   int
}

func (s *retrySchedule) NextBackOff() time.Duration {
	b := *s.cfg.Load()
	d := b.delay(s.n, b.jitter())
	s.n++
	return d
}

func (s *retrySchedule) Reset() { s.n = 0 }

var _ backoff.BackOff = (*retrySchedule)(nil)

// WithRetryBackOff makes Run reconnect on the OCPP schedule b (OCPP 2.0.1 Part
// 4 §5.4) instead of the exponential back-off of WithReconnectBackoff, and
// never give up. Client.SetRetryBackOff changes it later, for example when the
// CSMS writes the RetryBackOff variables.
func WithRetryBackOff(b RetryBackOff) Option {
	return optionFunc(func(c *clientConfig) { c.retryBackOff = &b })
}

// SetRetryBackOff replaces the OCPP reconnect schedule; the next reconnect
// attempt uses it (the count of failed attempts is kept). It turns the OCPP
// schedule on for a client built without WithRetryBackOff from the next call
// of Run.
func (c *Client) SetRetryBackOff(b RetryBackOff) {
	c.retry.Store(&b)
}
