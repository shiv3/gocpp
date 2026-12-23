package csms

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/stretchr/testify/require"
)

// The remote-call payload carries the outcome of a call made on another
// instance. Typed ocppj errors must keep their identity across it (the
// remoteSentinels doc comment); everything else is flattened to its text.
func TestRemoteErrorRoundTrip(t *testing.T) {
	sentinels := map[string]error{
		"not_connected": ocppj.ErrNotConnected, "conn_closed": ocppj.ErrConnClosed,
		"conn_closed_server": ocppj.ErrConnClosedByServer, "conn_dropped": ocppj.ErrConnDropped,
		"conn_replaced": ocppj.ErrConnReplaced, "call_timeout": ocppj.ErrCallTimeout,
		"call_cancelled": ocppj.ErrCallCancelled, "queue_full": ocppj.ErrQueueFull,
		"concurrent_limit": ocppj.ErrConcurrentCallLimit, "gateway_draining": ocppj.ErrGatewayDraining,
		"drain_timeout": ocppj.ErrDrainTimeout,
	}
	require.Len(t, remoteSentinels, len(sentinels), "every sentinel is pinned here")
	for name, sentinel := range sentinels {
		t.Run(name, func(t *testing.T) {
			re := encodeRemoteError(fmt.Errorf("wrapped: %w", sentinel))
			require.Equal(t, "sentinel", re.Kind)
			require.Equal(t, name, re.Sentinel)
			require.ErrorIs(t, decodeRemoteError(re), sentinel)
		})
	}

	t.Run("call error keeps code, description, details and result flag", func(t *testing.T) {
		in := &ocppj.CallError{Code: ocppj.ErrorCode("NotSupported"), Description: "nope",
			Details: map[string]any{"k": "v"}, IsResultError: true}
		re := encodeRemoteError(fmt.Errorf("outer: %w", in))
		require.Equal(t, "call_error", re.Kind)
		var out *ocppj.CallError
		require.ErrorAs(t, decodeRemoteError(re), &out)
		require.Equal(t, in, out)
	})
	t.Run("unknown error flattens to its text", func(t *testing.T) {
		re := encodeRemoteError(errors.New("disk on fire"))
		require.Equal(t, "other", re.Kind)
		got := decodeRemoteError(re)
		require.EqualError(t, got, "disk on fire")
		for _, s := range remoteSentinels {
			require.NotErrorIs(t, got, s)
		}
	})
	t.Run("unknown sentinel name falls back to the message", func(t *testing.T) {
		got := decodeRemoteError(&remoteError{Kind: "sentinel", Sentinel: "from_the_future", Message: "boom"})
		require.EqualError(t, got, "boom")
	})
	t.Run("unknown kind falls back to the message", func(t *testing.T) {
		require.EqualError(t, decodeRemoteError(&remoteError{Kind: "?", Message: "m"}), "m")
	})
}

func TestSetSessionAttrsNotConnected(t *testing.T) {
	srv := NewServer()
	err := srv.SetSessionAttrs(context.Background(), "ghost", map[string]string{"fw": "1"})
	require.ErrorIs(t, err, ocppj.ErrNotConnected)
}

func TestSoftMaxConnectionsAccessors(t *testing.T) {
	srv := NewServer(WithSoftMaxConnections(5))
	require.Equal(t, 5, srv.SoftMaxConnections())
	require.False(t, srv.overSoftMax(), "empty server is under the cap")
	srv.SetSoftMaxConnections(0)
	require.Equal(t, 0, srv.SoftMaxConnections())
	srv.SetSoftMaxConnections(-3)
	require.False(t, srv.overSoftMax(), "n <= 0 removes the cap")
	srv.SetSoftMaxConnections(1)
	srv.mu.Lock()
	srv.reserved = 1
	srv.mu.Unlock()
	require.True(t, srv.overSoftMax(), "reserved upgrades count toward the cap")
}

func TestUndrainOnIdleAndStoppedServer(t *testing.T) {
	srv := NewServer()
	require.NoError(t, srv.Undrain(context.Background()), "no-op on a server that is not draining")
	srv.draining.Store(true)
	require.NoError(t, srv.Undrain(context.Background()))
	require.False(t, srv.draining.Load(), "Undrain clears the draining flag")

	srv.drainActive.Store(true)
	require.ErrorIs(t, srv.Undrain(context.Background()), ErrDrainInProgress)
	srv.drainActive.Store(false)

	srv.stopping.Store(true)
	srv.draining.Store(true)
	require.NoError(t, srv.Undrain(context.Background()))
	require.True(t, srv.draining.Load(), "after Shutdown Undrain has no effect")
}

func TestTokenBucketAllow(t *testing.T) {
	t0 := time.Unix(1000, 0)
	b := newTokenBucket(2, 3) // 2 tokens/s, burst 3
	for i := 0; i < 3; i++ {
		require.True(t, b.allow(t0), "burst token %d", i)
	}
	require.False(t, b.allow(t0), "burst exhausted")
	require.False(t, b.allow(t0.Add(400*time.Millisecond)), "0.8 tokens is not enough")
	require.True(t, b.allow(t0.Add(500*time.Millisecond)), "1 token after 500ms at 2/s")
	require.False(t, b.allow(t0.Add(500*time.Millisecond)))
	// a long pause refills only up to the burst
	t1 := t0.Add(time.Hour)
	for i := 0; i < 3; i++ {
		require.True(t, b.allow(t1))
	}
	require.False(t, b.allow(t1))
	require.Equal(t, 1500*time.Millisecond, b.refillTime())
}

func TestTokenBucketBurstFloorIsOne(t *testing.T) {
	b := newTokenBucket(1, 0)
	require.True(t, b.allow(time.Unix(1, 0)))
	require.False(t, b.allow(time.Unix(1, 0)))
}

func TestJitterRetryAfterBounds(t *testing.T) {
	for _, base := range []time.Duration{time.Second, 10 * time.Second, time.Minute} {
		lo, hi := int(base.Seconds()*0.5+0.5), int(base.Seconds()*1.5+0.5)
		for i := 0; i < 200; i++ {
			n, err := strconv.Atoi(jitterRetryAfter(base))
			require.NoError(t, err)
			require.GreaterOrEqual(t, n, max(1, lo-1))
			require.LessOrEqual(t, n, hi+1)
		}
	}
	require.Equal(t, "1", jitterRetryAfter(0), "never below one second")
	require.Equal(t, "1", jitterRetryAfter(time.Millisecond))
}

type scriptedListener struct {
	mu    sync.Mutex
	conns []*closeTrackingConn
	err   error
}

func (l *scriptedListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.conns) == 0 {
		return nil, l.err
	}
	c := l.conns[0]
	l.conns = l.conns[1:]
	return c, nil
}
func (l *scriptedListener) Close() error   { return nil }
func (l *scriptedListener) Addr() net.Addr { return &net.TCPAddr{} }

type closeTrackingConn struct {
	net.Conn
	closed bool
}

func (c *closeTrackingConn) Close() error { c.closed = true; return nil }

func TestRateLimitListenerShedsConnectionsOverTheBurst(t *testing.T) {
	mk := func(n int) []*closeTrackingConn {
		out := make([]*closeTrackingConn, n)
		for i := range out {
			out[i] = &closeTrackingConn{}
		}
		return out
	}
	// A tiny rate means no refill during the test: burst 2 passes, the rest are
	// closed before the caller ever sees them.
	conns := mk(5)
	endErr := errors.New("listener closed")
	l := RateLimitListener(&scriptedListener{conns: conns, err: endErr}, 0.0001, 2)
	for i := 0; i < 2; i++ {
		c, err := l.Accept()
		require.NoError(t, err)
		require.Same(t, conns[i], c)
		require.False(t, conns[i].closed)
	}
	_, err := l.Accept() // sheds conns[2..4], then reports the listener error
	require.ErrorIs(t, err, endErr)
	for i := 2; i < 5; i++ {
		require.True(t, conns[i].closed, "conn %d over the limit must be closed", i)
	}
}

func TestRateLimitListenerDisabledReturnsOriginal(t *testing.T) {
	inner := &scriptedListener{}
	require.Same(t, net.Listener(inner), RateLimitListener(inner, 0, 10))
	require.Same(t, net.Listener(inner), RateLimitListener(inner, -1, 10))
}
