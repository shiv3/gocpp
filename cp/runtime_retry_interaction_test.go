package cp_test

import (
	"context"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shiv3/gocpp/cp"
	"github.com/shiv3/gocpp/csms"
	m16 "github.com/shiv3/gocpp/v16/messages"
	p16 "github.com/shiv3/gocpp/v16/profiles"
	"github.com/stretchr/testify/require"
)

// The run-time heartbeat interval (SetHeartbeatInterval) and the OCPP reconnect
// schedule (WithRetryBackOff / SetRetryBackOff) together: after the CSMS drops
// the connection, Run reconnects after the schedule's wait, the heartbeat loop of
// the new connection uses the interval that was set at run time (not the one
// from the options), and a changed interval or schedule applies to the following
// connection and attempt.
func TestRun_RetryBackOffAndRuntimeHeartbeatInterval(t *testing.T) {
	var beats atomic.Int64
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"))
	require.NoError(t, csms.On(srv, p16.Heartbeat,
		func(context.Context, *csms.Conn, m16.HeartbeatRequest) (m16.HeartbeatResponse, error) {
			beats.Add(1)
			return m16.HeartbeatResponse{CurrentTime: time.Now().UTC()}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	var connects atomic.Int64
	client := cp.NewClient("CP_1", "ws"+ts.URL[len("http"):]+"/ocpp/CP_1",
		cp.WithSubProtocols("ocpp1.6"),
		cp.WithHeartbeatInterval(time.Hour), // replaced at run time below
		cp.WithRetryBackOff(cp.RetryBackOff{WaitMinimum: 200 * time.Millisecond, RepeatTimes: 1}),
		cp.WithOnConnect(func() { connects.Add(1) }),
		cp.WithOnReconnect(func() {}))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()

	require.Eventually(t, func() bool { return connects.Load() == 1 }, 5*time.Second, 10*time.Millisecond)
	client.SetHeartbeatInterval(20 * time.Millisecond)
	require.Eventually(t, func() bool { return beats.Load() >= 3 }, 3*time.Second, 5*time.Millisecond)

	// Drop the connection from the CSMS side; Run reconnects after the schedule's wait.
	dropped := time.Now()
	require.NoError(t, srv.Disconnect(ctx, "CP_1"))
	require.Eventually(t, func() bool { return connects.Load() == 2 }, 5*time.Second, 10*time.Millisecond)
	require.GreaterOrEqual(t, time.Since(dropped), 200*time.Millisecond, "RetryBackOff wait before the reconnect")

	// The new connection runs the interval set at run time, not the one-hour option.
	n := beats.Load()
	require.Eventually(t, func() bool { return beats.Load() >= n+3 }, 3*time.Second, 5*time.Millisecond)

	// A new schedule and a longer interval apply from the next attempt / at once.
	client.SetRetryBackOff(cp.RetryBackOff{WaitMinimum: 50 * time.Millisecond})
	client.SetHeartbeatInterval(0)
	time.Sleep(60 * time.Millisecond) // a Heartbeat in flight may still land
	n = beats.Load()
	time.Sleep(150 * time.Millisecond)
	require.Equal(t, n, beats.Load(), "0 stops the heartbeat of the live connection")
	require.NoError(t, srv.Disconnect(ctx, "CP_1"))
	require.Eventually(t, func() bool { return connects.Load() == 3 }, 5*time.Second, 10*time.Millisecond)
	time.Sleep(150 * time.Millisecond)
	require.Equal(t, n, beats.Load(), "the interval 0 also holds for the next connection")

	cancel()
	require.NoError(t, <-done)
}
