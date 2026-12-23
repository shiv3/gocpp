package dispatcher

import (
	"context"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/core/transport"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

// A second CALL with the message id of a CALL that is still pending must fail
// before it is sent instead of taking over the first call's correlation entry
// (message ids are unique per sender, OCPP-J 1.6 errata §4.1.4, 2.0.1 Part 4 §4.1.4).
func TestDoCall_DuplicateMessageIDRejected(t *testing.T) {
	defer goleak.VerifyNone(t)
	f := transport.NewFakeWS("ocpp1.6")
	cfg := DefaultConfig()
	cfg.SerializeOutboundCalls = false
	c := NewConn("CP_1", f, cfg, NewHandlerRegistry())
	c.Start(context.Background())
	defer func() { _ = c.Close(nil) }()

	ctx := ocppj.ContextWithOutboundMessageID(context.Background(), "dup-1")
	first := make(chan error, 1)
	go func() {
		_, err := DoCall(ctx, c, "Heartbeat", []byte(`{}`))
		first <- err
	}()
	require.Equal(t, "dup-1", readOutboundCall(t, f))

	_, err := DoCall(ctx, c, "Heartbeat", []byte(`{}`))
	require.ErrorIs(t, err, ocppj.ErrDuplicateMessageID)
	select {
	case raw := <-f.Sent():
		t.Fatalf("duplicate CALL was sent: %s", raw)
	default:
	}

	// The first call still owns its entry and gets its own answer.
	f.Inject([]byte(`[3,"dup-1",{"currentTime":"2026-06-15T00:00:00Z"}]`))
	select {
	case err := <-first:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("first call did not get its answer")
	}
	require.Equal(t, 0, c.pending.len())
}
