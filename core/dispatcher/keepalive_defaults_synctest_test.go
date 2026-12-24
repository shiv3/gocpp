//go:build go1.25

package dispatcher

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shiv3/gocpp/core/transport"
	"github.com/stretchr/testify/require"
)

// With the default keepalive settings an idle but healthy peer whose pongs take
// 10 s (a loaded charger, a slow link) must stay connected: the read watchdog
// must leave a pong more time than ReadTimeout minus PingInterval used to (6 s).
func TestDefaultKeepalive_SlowPongKeepsConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := transport.NewFakeWS("ocpp1.6")
		var c *Conn
		f.SetPingFunc(func(ctx context.Context) error {
			select {
			case <-time.After(10 * time.Second):
			case <-ctx.Done():
				return ctx.Err()
			}
			c.NoteActivity() // what the transport's pong callback does
			return nil
		})
		c = NewConn("CP_1", f, DefaultConfig(), NewHandlerRegistry())
		c.Start(context.Background())
		defer func() { _ = c.Close(nil) }()

		time.Sleep(10 * time.Minute)
		synctest.Wait()
		require.NoError(t, c.Context().Err(), "healthy connection with 10 s pongs was closed: %v", context.Cause(c.Context()))
		require.GreaterOrEqual(t, f.PingCount(), int64(10))
	})
}

// A peer that never answers pings is still closed by the read watchdog after
// the default ReadTimeout (60 s) without inbound activity.
func TestDefaultKeepalive_DeadPeerClosedAfterReadTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := transport.NewFakeWS("ocpp1.6")
		f.SetPingFunc(func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		})
		c := NewConn("CP_1", f, DefaultConfig(), NewHandlerRegistry())
		c.Start(context.Background())
		defer func() { _ = c.Close(nil) }()

		time.Sleep(59 * time.Second)
		synctest.Wait()
		require.NoError(t, c.Context().Err())
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.Error(t, c.Context().Err())
		require.ErrorIs(t, context.Cause(c.Context()), errReadIdle)
	})
}
