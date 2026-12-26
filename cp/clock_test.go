package cp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/shiv3/gocpp/core/clock"
	"github.com/shiv3/gocpp/core/dispatcher"
	"github.com/shiv3/gocpp/core/transport"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

var simStart = time.Date(2031, 3, 4, 5, 6, 7, 0, time.UTC)

// The automatic Heartbeat is paced by the injected clock.
func TestWithClock_HeartbeatFollowsClock(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simStart)
	client := NewClient("CP_1", "ws://example.invalid", WithClock(clk),
		WithHeartbeatInterval(5*time.Minute))
	f := transport.NewFakeWS("ocpp1.6")
	cfg := client.cfg.dispatcher
	cfg.PingInterval, cfg.ReadTimeout = 0, 0
	dconn := dispatcher.NewConn(client.id, f, cfg, client.reg)
	dconn.Start(context.Background())
	defer func() { _ = dconn.Close(nil) }()
	client.startHeartbeat(dconn)

	require.Eventually(t, func() bool { return clk.Pending() >= 1 }, 5*time.Second, time.Millisecond)
	select {
	case m := <-f.Sent():
		t.Fatalf("heartbeat sent on wall time: %s", m)
	case <-time.After(30 * time.Millisecond):
	}
	clk.Advance(5 * time.Minute)
	select {
	case m := <-f.Sent():
		var frame []json.RawMessage
		require.NoError(t, json.Unmarshal(m, &frame))
		require.JSONEq(t, `"Heartbeat"`, string(frame[2]))
	case <-time.After(5 * time.Second):
		t.Fatal("no heartbeat after the clock advanced")
	}
}

// The reconnect back-off waits on the injected clock, so a one-hour back-off
// costs no wall time when the simulator advances.
func TestWithClock_ReconnectBackoffFollowsClock(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simStart)
	client := NewClient("CP_1", "ws://127.0.0.1:1", WithClock(clk))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- client.run(ctx, backoff.NewConstantBackOff(time.Hour)) }()

	next := func() time.Time {
		var at time.Time
		require.Eventually(t, func() bool {
			var ok bool
			at, ok = clk.NextDeadline()
			return ok
		}, 5*time.Second, time.Millisecond)
		return at
	}
	require.Equal(t, simStart.Add(time.Hour), next())
	clk.Advance(time.Hour) // second attempt fails, back-off armed again
	require.Eventually(t, func() bool {
		at, ok := clk.NextDeadline()
		return ok && at.Equal(simStart.Add(2*time.Hour))
	}, 5*time.Second, time.Millisecond)
	cancel()
	require.NoError(t, <-done)
}

// The offline queue's call timeout also runs on the clock.
func TestWithClock_OfflineQueueTimeoutFollowsClock(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simStart)
	client := NewClient("CP_1", "ws://example.invalid", WithClock(clk),
		WithCallTimeout(time.Hour), WithOfflineQueue(4))
	defer client.Close()

	errc := make(chan error, 1)
	go func() {
		_, err := CallRaw(context.Background(), client, "First", []byte(`{}`))
		errc <- err
	}()
	require.Eventually(t, func() bool { return client.queueLen() == 1 }, 5*time.Second, time.Millisecond)
	select {
	case err := <-errc:
		t.Fatalf("queued call timed out on wall time: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	clk.Advance(time.Hour)
	select {
	case err := <-errc:
		require.Error(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("queued call did not time out")
	}
}
