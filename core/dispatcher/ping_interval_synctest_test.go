//go:build go1.25

package dispatcher

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shiv3/gocpp/core/transport"
	"github.com/stretchr/testify/require"
)

// OCPP 2.0.1 Part 4 §8.4 / OCPP-J 1.6 §7: WebSocketPingInterval is writable and
// 0 disables pings. SetPingInterval changes a running connection: faster,
// off, and on again from a connection that started without pings.
func TestConn_SetPingInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := transport.NewFakeWS("ocpp1.6")
		var pings atomic.Int32
		f.SetPingFunc(func(context.Context) error {
			pings.Add(1)
			return nil
		})
		cfg := DefaultConfig()
		cfg.PingInterval = time.Hour
		cfg.PongWait = time.Second
		cfg.ReadTimeout = 0
		c := NewConn("CP_1", f, cfg, NewHandlerRegistry())
		c.Start(context.Background())
		defer func() { _ = c.Close(nil) }()

		synctest.Wait()
		c.SetPingInterval(time.Minute)
		time.Sleep(3*time.Minute + time.Second)
		synctest.Wait()
		require.EqualValues(t, 3, pings.Load(), "the new interval applies at once")

		c.SetPingInterval(0)
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		require.EqualValues(t, 3, pings.Load(), "0 stops the pings")

		c.SetPingInterval(time.Minute)
		time.Sleep(2*time.Minute + time.Second)
		synctest.Wait()
		require.EqualValues(t, 5, pings.Load(), "and they resume")
	})
}

func TestConn_SetPingIntervalStartsPingsOnAConnWithoutThem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := transport.NewFakeWS("ocpp1.6")
		var pings atomic.Int32
		f.SetPingFunc(func(context.Context) error {
			pings.Add(1)
			return nil
		})
		cfg := DefaultConfig()
		cfg.PingInterval = 0
		cfg.PongWait = time.Second
		cfg.ReadTimeout = 0
		c := NewConn("CP_1", f, cfg, NewHandlerRegistry())
		c.Start(context.Background())

		time.Sleep(time.Hour)
		synctest.Wait()
		require.Zero(t, pings.Load())
		c.SetPingInterval(time.Minute)
		time.Sleep(2*time.Minute + time.Second)
		synctest.Wait()
		require.EqualValues(t, 2, pings.Load())

		_ = c.Close(nil)
		c.SetPingInterval(time.Second) // after teardown: a no-op
		time.Sleep(time.Minute)
		synctest.Wait()
		require.EqualValues(t, 2, pings.Load())
	})
}
