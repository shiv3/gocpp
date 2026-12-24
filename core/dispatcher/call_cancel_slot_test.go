package dispatcher

import (
	"context"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/transport"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

// OCPP-J 1.6 §4.1.1 and OCPP 2.0.1 Part 4 §4.1.1: no new CALL until the previous
// one "has been responded to or has timed out". A caller that gives up (ctx
// cancelled) after its CALL was sent returns at once, but the slot stays taken
// until the answer arrives or CallTimeout elapses.

func noFrame(t *testing.T, f *transport.FakeWS, within time.Duration) {
	t.Helper()
	select {
	case raw := <-f.Sent():
		t.Fatalf("unexpected frame while the first CALL is unanswered: %s", raw)
	case <-time.After(within):
	}
}

func nextFrame(t *testing.T, f *transport.FakeWS) []byte {
	t.Helper()
	select {
	case raw := <-f.Sent():
		return raw
	case <-time.After(2 * time.Second):
		t.Fatal("no frame sent")
		return nil
	}
}

func TestDoCall_CancelledCallerKeepsSlotUntilAnswer(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	c, f := newTestConn(t, nil)

	ctx, cancel := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() {
		_, err := DoCall(ctx, c, "First", []byte(`{}`))
		firstErr <- err
	}()
	first := nextFrame(t, f)
	require.Equal(t, "First", callAction(t, first))

	secondErr := make(chan error, 1)
	go func() {
		_, err := DoCall(context.Background(), c, "Second", []byte(`{}`))
		secondErr <- err
	}()
	waitQueued(t, c, 1)

	cancel()
	select {
	case err := <-firstErr:
		require.ErrorIs(t, err, context.Canceled, "the cancelled caller returns promptly")
	case <-time.After(time.Second):
		t.Fatal("cancelled caller did not return")
	}
	noFrame(t, f, 100*time.Millisecond)
	require.Equal(t, 1, c.Stats().PendingCalls, "the first CALL is still awaited")

	// The late answer frees the slot; the queued CALL goes out.
	f.Inject([]byte(`[3,"` + callID(t, first) + `",{}]`))
	second := nextFrame(t, f)
	require.Equal(t, "Second", callAction(t, second))
	f.Inject([]byte(`[3,"` + callID(t, second) + `",{}]`))
	require.NoError(t, <-secondErr)
}

func TestDoCall_CancelledCallerKeepsSlotUntilCallTimeout(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	c, f := newTestConn(t, func(cfg *Config) { cfg.CallTimeout = 300 * time.Millisecond })

	ctx, cancel := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() {
		_, err := DoCall(ctx, c, "First", []byte(`{}`))
		firstErr <- err
	}()
	nextFrame(t, f)
	start := time.Now()
	cancel()
	require.ErrorIs(t, <-firstErr, context.Canceled)

	secondErr := make(chan error, 1)
	go func() {
		_, err := DoCall(context.Background(), c, "Second", []byte(`{}`))
		secondErr <- err
	}()
	second := nextFrame(t, f)
	require.GreaterOrEqual(t, time.Since(start), 250*time.Millisecond, "second CALL sent before the first timed out")
	require.Equal(t, "Second", callAction(t, second))
	f.Inject([]byte(`[3,"` + callID(t, second) + `",{}]`))
	require.NoError(t, <-secondErr)
	require.Equal(t, 0, c.Stats().PendingCalls)
}

func TestDoCallAsync_CancelledCallerKeepsSlotUntilAnswer(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	c, f := newTestConn(t, nil)

	ctx, cancel := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	require.NoError(t, DoCallAsync(ctx, c, "First", []byte(`{}`), func(_ []byte, err error) { firstErr <- err }))
	first := nextFrame(t, f)

	secondErr := make(chan error, 1)
	require.NoError(t, DoCallAsync(context.Background(), c, "Second", []byte(`{}`), func(_ []byte, err error) { secondErr <- err }))
	waitQueued(t, c, 1)

	cancel()
	select {
	case err := <-firstErr:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("cancelled async caller did not get its callback")
	}
	noFrame(t, f, 100*time.Millisecond)

	f.Inject([]byte(`[3,"` + callID(t, first) + `",{}]`))
	second := nextFrame(t, f)
	require.Equal(t, "Second", callAction(t, second))
	f.Inject([]byte(`[3,"` + callID(t, second) + `",{}]`))
	require.NoError(t, <-secondErr)
}

// Closing the connection ends a held slot as well (no goroutine left behind).
func TestDoCall_CancelledCallerSlotEndsWithConnection(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	c, f := newTestConn(t, nil)

	ctx, cancel := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() {
		_, err := DoCall(ctx, c, "First", []byte(`{}`))
		firstErr <- err
	}()
	nextFrame(t, f)
	cancel()
	require.ErrorIs(t, <-firstErr, context.Canceled)
	require.NoError(t, c.Close(nil))
	require.Equal(t, 0, c.Stats().PendingCalls)
}
