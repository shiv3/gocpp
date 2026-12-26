package dispatcher

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/clock"
	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/core/transport"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

type clockTestKey struct{}

var simStart = time.Date(2031, 3, 4, 5, 6, 7, 0, time.UTC)

func clockConfig(clk clock.Clock) Config {
	cfg := DefaultConfig()
	cfg.Clock = clk
	cfg.PingInterval = 0
	cfg.PongWait = 0
	cfg.ReadTimeout = 0
	return cfg
}

// A CALL that is never answered times out when the injected clock passes
// CallTimeout, however little wall time went by.
func TestClock_CallTimeoutFollowsClock(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simStart)
	f := transport.NewFakeWS("ocpp1.6")
	cfg := clockConfig(clk)
	cfg.CallTimeout = time.Hour
	c := NewConn("CP_1", f, cfg, NewHandlerRegistry())
	c.Start(context.Background())
	defer func() { _ = c.Close(nil) }()

	errc := make(chan error, 1)
	go func() {
		_, err := DoCall(context.Background(), c, "Heartbeat", []byte(`{}`))
		errc <- err
	}()
	<-f.Sent()
	require.Eventually(t, func() bool { return clk.Pending() == 1 }, 5*time.Second, time.Millisecond)

	clk.Advance(59 * time.Minute)
	select {
	case err := <-errc:
		t.Fatalf("call ended early: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	clk.Advance(time.Minute)
	select {
	case err := <-errc:
		require.ErrorIs(t, err, ocppj.ErrCallTimeout)
	case <-time.After(5 * time.Second):
		t.Fatal("call did not time out")
	}
}

// The read-idle watchdog counts clock time: an hour of simulated silence closes
// the connection, activity re-arms it.
func TestClock_ReadWatchdogFollowsClock(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simStart)
	cfg := clockConfig(clk)
	cfg.ReadTimeout = time.Hour
	c := NewConn("CP_1", transport.NewFakeWS("ocpp1.6"), cfg, NewHandlerRegistry())
	c.Start(context.Background())
	defer func() { _ = c.Close(nil) }()

	clk.Advance(40 * time.Minute)
	c.NoteActivity()
	clk.Advance(30 * time.Minute) // 70 min since start, 30 since activity
	time.Sleep(20 * time.Millisecond)
	require.NoError(t, c.Context().Err())

	clk.Advance(31 * time.Minute) // 61 min idle
	select {
	case <-c.Context().Done():
	case <-time.After(5 * time.Second):
		t.Fatal("watchdog did not fire")
	}
	require.ErrorContains(t, context.Cause(c.Context()), "read idle timeout")
}

// Stats timestamps and the keepalive ticker run on the clock.
func TestClock_StatsAndKeepalive(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simStart)
	c := NewConn("CP_1", transport.NewFakeWS("ocpp1.6"), clockConfig(clk), NewHandlerRegistry())
	c.Start(context.Background())
	defer func() { _ = c.Close(nil) }()

	require.True(t, c.Stats().ConnectedAt.Equal(simStart), "ConnectedAt %v", c.Stats().ConnectedAt)
	ticks := make(chan struct{}, 8)
	c.StartKeepalive(5*time.Minute, func(context.Context) { ticks <- struct{}{} })
	require.Eventually(t, func() bool { return clk.Pending() == 1 }, 5*time.Second, time.Millisecond)
	for i := range 3 {
		clk.Advance(5 * time.Minute)
		select {
		case <-ticks:
		case <-time.After(5 * time.Second):
			t.Fatalf("keepalive tick %d missing", i)
		}
	}
	c.NoteActivity()
	require.True(t, c.Stats().LastReceivedAt.Equal(simStart.Add(15*time.Minute)))
}

// WebSocket pings are paced by the clock.
func TestClock_PingPacing(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simStart)
	f := transport.NewFakeWS("ocpp1.6")
	cfg := clockConfig(clk)
	cfg.PingInterval = time.Minute
	cfg.PongWait = time.Minute
	c := NewConn("CP_1", f, cfg, NewHandlerRegistry())
	c.Start(context.Background())
	defer func() { _ = c.Close(nil) }()

	require.Eventually(t, func() bool { return clk.Pending() == 1 }, 5*time.Second, time.Millisecond)
	for want := int64(1); want <= 3; want++ {
		clk.Advance(time.Minute)
		require.Eventually(t, func() bool { return f.PingCount() == want && clk.Pending() == 1 },
			5*time.Second, time.Millisecond, "ping %d", want)
	}
}

// HandlerTimeout is measured on the clock and the failure is the usual
// InternalError.
func TestClock_HandlerTimeoutFollowsClock(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simStart)
	f := transport.NewFakeWS("ocpp1.6")
	reg := NewHandlerRegistry()
	reg.Register("Hang", func(ctx context.Context, c *Conn, p []byte) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	cfg := clockConfig(clk)
	cfg.HandlerTimeout = time.Hour
	c := NewConn("CP_1", f, cfg, reg)
	c.Start(context.Background())
	defer func() { _ = c.Close(nil) }()

	f.Inject([]byte(`[2,"h1","Hang",{}]`))
	require.Eventually(t, func() bool { return clk.Pending() == 1 }, 5*time.Second, time.Millisecond)
	select {
	case m := <-f.Sent():
		t.Fatalf("handler timed out on wall time: %s", m)
	case <-time.After(30 * time.Millisecond):
	}
	clk.Advance(time.Hour)
	select {
	case m := <-f.Sent():
		require.Contains(t, string(m), `[4,"h1","InternalError"`)
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not time out")
	}
}

// The inbound rate limit refills with clock time, not wall time.
func TestClock_InboundRateRefillsOnClock(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simStart)
	f := transport.NewFakeWS("ocpp1.6")
	reg := NewHandlerRegistry()
	reg.Register("Heartbeat", func(context.Context, *Conn, []byte) ([]byte, error) { return []byte(`{}`), nil })
	cfg := clockConfig(clk)
	cfg.InboundRate, cfg.InboundBurst = 1, 1 // one message per simulated second
	c := NewConn("CP_1", f, cfg, reg)
	c.Start(context.Background())
	defer func() { _ = c.Close(nil) }()

	kind := func(id string) float64 {
		f.Inject([]byte(`[2,"` + id + `","Heartbeat",{}]`))
		var arr []any
		require.NoError(t, json.Unmarshal(<-f.Sent(), &arr))
		return arr[0].(float64)
	}
	require.EqualValues(t, 3, kind("a"))
	require.EqualValues(t, 4, kind("b"), "bucket empty: refused")
	clk.Advance(time.Second)
	require.EqualValues(t, 3, kind("c"), "refilled after a simulated second")
}

// A handler that derives its own context from the one it was given and returns
// that context's error is still classified as a handler timeout.
func TestClock_HandlerTimeoutThroughDerivedContext(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simStart)
	f := transport.NewFakeWS("ocpp1.6")
	reg := NewHandlerRegistry()
	reg.Register("Hang", func(ctx context.Context, c *Conn, p []byte) ([]byte, error) {
		d1, cancel1 := context.WithCancel(ctx)
		defer cancel1()
		d2, cancel2 := context.WithTimeout(context.WithValue(d1, clockTestKey{}, 1), 24*time.Hour)
		defer cancel2()
		<-d2.Done()
		return nil, d2.Err()
	})
	cfg := clockConfig(clk)
	cfg.HandlerTimeout = time.Hour
	c := NewConn("CP_1", f, cfg, reg)
	c.Start(context.Background())
	defer func() { _ = c.Close(nil) }()

	f.Inject([]byte(`[2,"h1","Hang",{}]`))
	require.Eventually(t, func() bool { return clk.Pending() >= 1 }, 5*time.Second, time.Millisecond)
	clk.Advance(time.Hour)
	select {
	case m := <-f.Sent():
		require.Contains(t, string(m), `"InternalError","handler timed out"`)
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not time out")
	}
}
