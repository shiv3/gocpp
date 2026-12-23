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

func heartbeatServer(t *testing.T) (string, *atomic.Int64, func()) {
	t.Helper()
	var beats atomic.Int64
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"))
	require.NoError(t, csms.On(srv, p16.Heartbeat,
		func(context.Context, *csms.Conn, m16.HeartbeatRequest) (m16.HeartbeatResponse, error) {
			beats.Add(1)
			return m16.HeartbeatResponse{CurrentTime: time.Now().UTC()}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	return "ws" + ts.URL[len("http"):] + "/ocpp/CP_1", &beats, ts.Close
}

// OCPP 2.0.1 Part 2 B01.FR.04 (and the 1.6 BootNotification interval): the
// station adjusts its heartbeat interval to the one the CSMS returns. With
// SetHeartbeatInterval it does so on the live connection: start, stop, restart.
func TestClient_SetHeartbeatInterval(t *testing.T) {
	url, beats, done := heartbeatServer(t)
	defer done()
	client := cp.NewClient("CP_1", url, cp.WithSubProtocols("ocpp1.6"))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, client.Connect(ctx))
	defer client.Close()

	time.Sleep(100 * time.Millisecond)
	require.Zero(t, beats.Load(), "no heartbeat without an interval")

	client.SetHeartbeatInterval(20 * time.Millisecond)
	require.Eventually(t, func() bool { return beats.Load() >= 3 }, 3*time.Second, 5*time.Millisecond)

	client.SetHeartbeatInterval(0)
	time.Sleep(50 * time.Millisecond) // a Heartbeat in flight may still land
	n := beats.Load()
	time.Sleep(150 * time.Millisecond)
	require.Equal(t, n, beats.Load(), "0 stops the heartbeat")

	client.SetHeartbeatInterval(20 * time.Millisecond)
	require.Eventually(t, func() bool { return beats.Load() >= n+3 }, 3*time.Second, 5*time.Millisecond)
}

// A long configured interval is replaced at once, not after it elapses.
func TestClient_SetHeartbeatIntervalShortensAPendingInterval(t *testing.T) {
	url, beats, done := heartbeatServer(t)
	defer done()
	client := cp.NewClient("CP_1", url, cp.WithSubProtocols("ocpp1.6"), cp.WithHeartbeatInterval(time.Hour))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, client.Connect(ctx))
	defer client.Close()

	client.SetHeartbeatInterval(20 * time.Millisecond)
	require.Eventually(t, func() bool { return beats.Load() >= 2 }, 3*time.Second, 5*time.Millisecond)
}

// SetPingInterval before Connect is used by the next connection; after it, by
// the live one (see dispatcher TestConn_SetPingInterval for the timing).
func TestClient_SetPingIntervalBeforeAndAfterConnect(t *testing.T) {
	url, _, done := heartbeatServer(t)
	defer done()
	client := cp.NewClient("CP_1", url, cp.WithSubProtocols("ocpp1.6"))
	client.SetPingInterval(0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, client.Connect(ctx))
	defer client.Close()
	client.SetPingInterval(10 * time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	require.True(t, client.IsConnected(), "pings are answered, the link stays up")
}
