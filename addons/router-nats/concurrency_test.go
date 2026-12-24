package routernats

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// NATS calls a subscription's handler sequentially. A remote call that waits
// for a slow charge point must not hold up the calls behind it.
func TestServeRemoteServesRequestsConcurrently(t *testing.T) {
	var gotHandler func(inboundMessage)
	sub := &fakeSubscription{}
	subscribed := make(chan struct{})
	tr := fakeTransport{
		subscribeFunc: func(_ string, handler func(inboundMessage)) (subscription, error) {
			gotHandler = handler
			close(subscribed)
			return sub, nil
		},
	}
	r := newTestRouter(tr, "B", newFakeRegistry(nil))

	fastDone := make(chan struct{})
	release := make(chan struct{})
	var slowFinished atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- r.ServeRemote(ctx, func(_ context.Context, cpID, _ string, _ []byte) ([]byte, error) {
			if cpID == "SLOW" {
				<-release
				slowFinished.Store(true)
			}
			return []byte(`{"status":"Accepted"}`), nil
		})
	}()
	<-subscribed

	resp := make(chan string, 2)
	msg := func(cpID string) inboundMessage {
		return inboundMessage{
			data:    mustMarshal(requestEnvelope{CPID: cpID, Action: "Reset", Payload: json.RawMessage(`{}`)}),
			respond: func(responseEnvelope) { resp <- cpID },
		}
	}
	go func() {
		// One delivery goroutine, as NATS does per subscription.
		gotHandler(msg("SLOW"))
		gotHandler(msg("FAST"))
		close(fastDone)
	}()
	select {
	case got := <-resp:
		if got != "FAST" {
			t.Fatalf("first response for %s, want FAST", got)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("FAST request was not answered while SLOW was in progress")
	}
	<-fastDone

	// Cancel while SLOW is in flight: ServeRemote returns only after it.
	cancel()
	select {
	case err := <-errCh:
		t.Fatalf("ServeRemote returned %v with a request in flight", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("ServeRemote error = %v", err)
	}
	if !slowFinished.Load() {
		t.Fatal("ServeRemote returned before the in-flight request finished")
	}
	if got := <-resp; got != "SLOW" {
		t.Fatalf("response for %s", got)
	}
}
