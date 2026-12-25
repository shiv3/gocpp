package cp

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// OCPP 2.0.1 Part 4 §5.4: first wait RetryBackOffWaitMinimum (+ random part),
// double after every failure at most RetryBackOffRepeatTimes times, then keep
// the last wait; reset after a successful connection.
func TestRetrySchedule_DoublesRepeatTimesThenHolds(t *testing.T) {
	var cfg atomic.Pointer[RetryBackOff]
	cfg.Store(&RetryBackOff{WaitMinimum: 10 * time.Second, RepeatTimes: 3})
	s := &retrySchedule{cfg: &cfg}
	var got []time.Duration
	for i := 0; i < 6; i++ {
		got = append(got, s.NextBackOff())
	}
	require.Equal(t, []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second, 80 * time.Second, 80 * time.Second}, got)
	s.Reset()
	require.Equal(t, 10*time.Second, s.NextBackOff(), "reset to WaitMinimum after a success")
}

// RetryBackOffRandomRange: a new random value of at most RandomRange on every
// attempt, including the first, never below the doubled minimum.
func TestRetrySchedule_RandomPartBounded(t *testing.T) {
	var cfg atomic.Pointer[RetryBackOff]
	cfg.Store(&RetryBackOff{WaitMinimum: time.Second, RandomRange: 500 * time.Millisecond, RepeatTimes: 1})
	s := &retrySchedule{cfg: &cfg}
	seen := map[time.Duration]bool{}
	for i := 0; i < 200; i++ {
		s.Reset()
		d0, d1 := s.NextBackOff(), s.NextBackOff()
		require.GreaterOrEqual(t, d0, time.Second)
		require.LessOrEqual(t, d0, 1500*time.Millisecond)
		require.GreaterOrEqual(t, d1, 2*time.Second)
		require.LessOrEqual(t, d1, 2500*time.Millisecond)
		seen[d0] = true
	}
	require.Greater(t, len(seen), 1, "the random part varies")
}

// The variables are ReadWrite: a change applies from the next attempt, and the
// count of failures in a row is kept.
func TestRetrySchedule_ChangeAppliesToNextAttempt(t *testing.T) {
	var cfg atomic.Pointer[RetryBackOff]
	cfg.Store(&RetryBackOff{WaitMinimum: time.Second, RepeatTimes: 5})
	s := &retrySchedule{cfg: &cfg}
	require.Equal(t, time.Second, s.NextBackOff())
	cfg.Store(&RetryBackOff{WaitMinimum: 3 * time.Second, RepeatTimes: 5})
	require.Equal(t, 6*time.Second, s.NextBackOff())
}

func TestRetryBackOff_DelayDoesNotOverflow(t *testing.T) {
	b := RetryBackOff{WaitMinimum: time.Hour, RepeatTimes: 1 << 20}
	d := b.delay(1<<20, 0)
	require.Positive(t, d)
	require.Zero(t, RetryBackOff{RepeatTimes: -1, WaitMinimum: -time.Second}.delay(3, 0))
}
