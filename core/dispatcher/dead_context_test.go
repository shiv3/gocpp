package dispatcher

import (
	"context"
	"testing"

	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/core/transport"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

// A caller whose context already ended gets its error and nothing reaches the
// peer, also when the call slot and the write lock are free; the slot is
// released for the next call.
func TestDeadContextSendsNothing(t *testing.T) {
	dead, cancel := context.WithCancel(context.Background())
	cancel()

	for _, serialize := range []bool{true, false} {
		t.Run(map[bool]string{true: "serialized", false: "concurrent"}[serialize], func(t *testing.T) {
			t.Cleanup(func() { goleak.VerifyNone(t) })
			c, f := newTestConn(t, func(cfg *Config) { cfg.SerializeOutboundCalls = serialize })

			sent := false
			_, err := DoCall(WithSentHook(dead, func() { sent = true }), c, "Reset", []byte(`{}`))
			require.ErrorIs(t, err, context.Canceled)
			require.False(t, sent, "the sent hook must not report a CALL that was not written")

			got := make(chan error, 1)
			require.NoError(t, DoCallAsync(dead, c, "Reset", []byte(`{}`), func(_ []byte, err error) { got <- err }))
			require.ErrorIs(t, <-got, context.Canceled)
			require.Empty(t, f.Sent(), "nothing may be written for a dead context")

			done := make(chan error, 1)
			go func() {
				_, err := DoCall(context.Background(), c, "Next", []byte(`{}`))
				done <- err
			}()
			raw := <-f.Sent()
			require.Equal(t, "Next", callAction(t, raw))
			f.Inject([]byte(`[3,"` + callID(t, raw) + `",{}]`))
			require.NoError(t, <-done)
		})
	}

	t.Run("SEND", func(t *testing.T) {
		f := transport.NewFakeWS("ocpp2.1")
		c := NewConn("CP_1", f, DefaultConfig(), NewHandlerRegistry())
		c.Start(context.Background())
		t.Cleanup(func() { _ = c.Close(nil) })
		require.Equal(t, ocppj.V21, c.version)
		require.ErrorIs(t, DoSend(dead, c, "NotifyPeriodicEventStream", []byte(`{}`)), context.Canceled)
		require.Empty(t, f.Sent())
	})
}
