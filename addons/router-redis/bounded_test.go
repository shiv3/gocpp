package routerredis

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// ServeRemote runs at most WithMaxConcurrentRequests handlers at once, serves
// every request in the end, and returns only after the running ones finished.
func TestServeRemoteBoundsConcurrentHandlers(t *testing.T) {
	br := newFakeBroker()
	r := newRouter(br, "B", newFakeRegistry(nil), WithMaxConcurrentRequests(2))
	release := make(chan struct{})
	var running, peak, done atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- r.ServeRemote(ctx, func(context.Context, string, string, []byte) ([]byte, error) {
			n := running.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			<-release
			running.Add(-1)
			done.Add(1)
			return []byte(`{}`), nil
		})
	}()
	br.waitForSubscribers(t, r.requestChannel("B"), 1)

	// Deliver straight into the subscription channel, as go-redis does.
	br.mu.Lock()
	sub := br.subs[r.requestChannel("B")][0]
	br.mu.Unlock()
	for i := range 6 {
		b, _ := json.Marshal(requestEnvelope{Version: envelopeVersion, ID: string(rune('a' + i)), CPID: "CP", Action: "Reset", ReplyChannel: "reply"})
		sub.ch <- &redis.Message{Channel: sub.channel, Payload: string(b)}
	}
	time.Sleep(50 * time.Millisecond)
	if p := peak.Load(); p != 2 {
		t.Fatalf("peak concurrent handlers %d, want 2", p)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for done.Load() < 6 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if n := done.Load(); n != 6 {
		t.Fatalf("%d of 6 requests served", n)
	}
	cancel()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("ServeRemote error = %v", err)
	}
}

// ServeRemote does not return while a handler is still running.
func TestServeRemoteWaitsForRunningHandlers(t *testing.T) {
	br := newFakeBroker()
	r := newRouter(br, "B", newFakeRegistry(nil))
	started := make(chan struct{})
	release := make(chan struct{})
	var finished atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- r.ServeRemote(ctx, func(context.Context, string, string, []byte) ([]byte, error) {
			close(started)
			<-release
			finished.Store(true)
			return nil, nil
		})
	}()
	br.waitForSubscribers(t, r.requestChannel("B"), 1)
	b, _ := json.Marshal(requestEnvelope{Version: envelopeVersion, ID: "x", CPID: "CP", Action: "Reset", ReplyChannel: "reply"})
	br.mu.Lock()
	sub := br.subs[r.requestChannel("B")][0]
	br.mu.Unlock()
	sub.ch <- &redis.Message{Channel: sub.channel, Payload: string(b)}
	<-started
	cancel()
	select {
	case err := <-errCh:
		t.Fatalf("ServeRemote returned %v with a handler running", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("ServeRemote error = %v", err)
	}
	if !finished.Load() {
		t.Fatal("returned before the handler finished")
	}
}
