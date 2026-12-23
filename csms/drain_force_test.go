package csms_test

import (
	"context"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/csms"
	"github.com/shiv3/gocpp/v16/messages"
	"github.com/shiv3/gocpp/v16/profiles"
	"github.com/stretchr/testify/require"
)

// DrainOptions.IdleGrace: a session that is still busy when the grace ends is
// closed anyway, so a charger that never answers cannot stall a deploy.
func TestDrain_BusySessionIsForceClosedAfterIdleGrace(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srv, ts := newDrainServer(t)
	cps := connectAll(ctx, t, srv, ts.URL, 2)
	stuck := cps[0]
	// Swap the charger's answering for one that never replies: its read loop
	// still records how the socket ends, but no goroutine outlives the test.
	stuck.silent.Store(true)

	conn, ok := srv.Get(stuck.id)
	require.True(t, ok)
	callDone := make(chan error, 1)
	go func() {
		_, err := csms.Call(ctx, conn, profiles.Reset, messages.ResetRequest{Type: messages.ResetRequestTypeSoft})
		callDone <- err
	}()
	require.Eventually(t, func() bool { return stuck.received.Load() == 1 }, 5*time.Second, 5*time.Millisecond)

	var last csms.DrainProgress
	err := srv.Drain(ctx, csms.DrainOptions{
		Window: 20 * time.Second, Rate: 50, IdleGrace: 300 * time.Millisecond,
		OnProgress: func(p csms.DrainProgress) { last = p },
	})
	require.NoError(t, err)
	require.Equal(t, 2, last.Total)
	require.Equal(t, 2, last.Closed)
	require.Equal(t, 1, last.Forced, "only the stuck session needed a forced close")

	require.Error(t, <-callDone, "the unanswered call fails when its session is force-closed")
	require.Eventually(t, func() bool { return stuck.closedAt.Load() != 0 }, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, int32(websocket.StatusServiceRestart), stuck.code.Load())
	require.Empty(t, srv.Connections())
}
