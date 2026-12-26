package csms_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/core/observability"
	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/core/storage/memory"
	"github.com/shiv3/gocpp/csms"
	"github.com/shiv3/gocpp/gateway"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

// holdResults returns a frame observer that parks the reader on every CALLRESULT
// it reads (the answer has been received but not processed) until release is
// closed, and signals each parked frame on held.
func holdResults(held chan<- struct{}, release <-chan struct{}) observability.FrameObserver {
	return func(_ context.Context, ev observability.FrameEvent) {
		if ev.Direction == observability.FrameIn && ev.Type == ocppj.CallResult {
			held <- struct{}{}
			<-release
		}
	}
}

func answerAccepted(ctx context.Context, t *testing.T, c *websocket.Conn) {
	t.Helper()
	_, data, err := c.Read(ctx)
	require.NoError(t, err)
	var arr []json.RawMessage
	require.NoError(t, json.Unmarshal(data, &arr))
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`[3,`+string(arr[1])+`,{"status":"Accepted"}]`)))
}

// Cluster: the station answers Reset on node A and reconnects to node B at once.
// B claims the session, A's reconcile pass displaces the old socket; the answer
// already received by A's reader must complete the call, not fail it as replaced.
func TestCluster_AnswerAlreadyReceivedIsNotLostOnDisplace(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	reg := memory.NewSessionRegistry()
	cfg := csms.SessionConfig{ReconcileInterval: 20 * time.Millisecond, HeartbeatInterval: 20 * time.Millisecond}

	held := make(chan struct{}, 4)
	release := make(chan struct{})
	cfgA := cfg
	cfgA.GatewayID = "A"
	a := csms.NewServer(csms.WithSubProtocols("ocpp1.6"), csms.WithSessionRegistry(reg, cfgA),
		csms.WithWebSocketPingInterval(0), csms.WithWebSocketReadTimeout(0),
		csms.WithFrameObserver(holdResults(held, release)))
	cfgB := cfg
	cfgB.GatewayID = "B"
	b := csms.NewServer(csms.WithSubProtocols("ocpp1.6"), csms.WithSessionRegistry(reg, cfgB),
		csms.WithWebSocketPingInterval(0), csms.WithWebSocketReadTimeout(0))
	ta, tb := httptest.NewServer(a.Handler()), httptest.NewServer(b.Handler())
	defer func() { ta.Close(); tb.Close(); a.Close(); b.Close() }()

	dial := func(ts *httptest.Server) *websocket.Conn {
		c, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP_1", &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
		require.NoError(t, err)
		return c
	}
	old := dial(ta)
	defer func() { _ = old.CloseNow() }()
	require.Eventually(t, func() bool { _, ok := a.Get("CP_1"); return ok }, 5*time.Second, time.Millisecond)
	conn, _ := a.Get("CP_1")

	type res struct {
		r   gwResetResp
		err error
	}
	out := make(chan res, 1)
	go func() {
		r, err := csms.Call(ctx, conn, gwResetMsg, gwReset{Type: "Hard"})
		out <- res{r, err}
	}()
	answerAccepted(ctx, t, old)
	<-held // A's reader has the answer and is parked on it

	fresh := dial(tb) // the station reconnects, to the other node
	defer func() { _ = fresh.CloseNow() }()
	// A's reconcile pass runs and starts closing the superseded socket while the
	// reader is still parked; release it a little later, inside the drain bound.
	time.Sleep(80 * time.Millisecond)
	close(release)

	select {
	case r := <-out:
		require.NoError(t, r.err, "the answer had already arrived on the old socket")
		require.Equal(t, "Accepted", r.r.Status)
	case <-time.After(10 * time.Second):
		t.Fatal("call did not complete")
	}
	// The old socket is still closed as superseded afterwards.
	_, _, rerr := old.Read(ctx)
	require.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(rerr), "got %v", rerr)
	require.Eventually(t, func() bool { _, ok := a.Get("CP_1"); return !ok }, 5*time.Second, 10*time.Millisecond)
}

// Gateway: the backend tells the old gateway to close a replaced session
// (ControlReplaced) while the answer to a pending call is on that session's
// socket but not yet read.
func TestGateway_ControlReplacedLetsReceivedAnswerComplete(t *testing.T) {
	defer goleak.VerifyNone(t)
	held := make(chan struct{}, 4)
	release := make(chan struct{})
	r := newRig(t, []csms.Option{csms.WithFrameObserver(holdResults(held, release)),
		csms.WithWebSocketPingInterval(0), csms.WithWebSocketReadTimeout(0)}, nil)
	defer r.close()
	r.serve()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	station := dialRaw(t, r, "CP_1")
	defer func() { _ = station.CloseNow() }()
	var h *csms.Conn
	require.Eventually(t, func() bool {
		var err error
		h, err = r.be.Lookup(ctx, "CP_1")
		return err == nil
	}, 2*time.Second, 5*time.Millisecond)
	ref, ok := h.GatewaySession()
	require.True(t, ok)

	type res struct {
		r   gwResetResp
		err error
	}
	out := make(chan res, 1)
	go func() {
		rr, err := csms.Call(ctx, h, gwResetMsg, gwReset{Type: "Hard"})
		out <- res{rr, err}
	}()
	answerAccepted(ctx, t, station)
	<-held
	start := time.Now()
	require.NoError(t, r.hub.Backend().Control(ctx, gateway.ControlRequest{Target: ref, Op: gateway.ControlReplaced, Reason: "test"}))
	require.Less(t, time.Since(start), 50*time.Millisecond, "Control must not wait for the drain")
	time.Sleep(30 * time.Millisecond)
	close(release)

	select {
	case got := <-out:
		require.NoError(t, got.err, "the answer had already arrived on the old socket")
		require.Equal(t, "Accepted", got.r.Status)
	case <-time.After(10 * time.Second):
		t.Fatal("call did not complete")
	}
}

// A silent old socket costs only its own connection the bounded wait: Control
// returns at once, another station on the same gateway is served meanwhile, and
// the unanswered call fails as replaced within the bound.
func TestGateway_ControlReplacedSilentSocketDelaysOnlyItself(t *testing.T) {
	defer goleak.VerifyNone(t)
	r := newRig(t, []csms.Option{csms.WithWebSocketPingInterval(0), csms.WithWebSocketReadTimeout(0)}, nil)
	defer r.close()
	r.serve()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	mute := dialRaw(t, r, "CP_MUTE")
	defer func() { _ = mute.CloseNow() }()
	other := dialRaw(t, r, "CP_OTHER")
	defer func() { _ = other.CloseNow() }()
	var hm, ho *csms.Conn
	require.Eventually(t, func() bool {
		var e1, e2 error
		hm, e1 = r.be.Lookup(ctx, "CP_MUTE")
		ho, e2 = r.be.Lookup(ctx, "CP_OTHER")
		return e1 == nil && e2 == nil
	}, 2*time.Second, 5*time.Millisecond)
	ref, _ := hm.GatewaySession()

	errc := make(chan error, 1)
	go func() {
		_, err := csms.Call(ctx, hm, gwResetMsg, gwReset{Type: "Hard"})
		errc <- err
	}()
	_, _, err := mute.Read(ctx) // the CALL reached the station, which stays silent
	require.NoError(t, err)

	start := time.Now()
	require.NoError(t, r.hub.Backend().Control(ctx, gateway.ControlRequest{Target: ref, Op: gateway.ControlReplaced, Reason: "test"}))
	require.Less(t, time.Since(start), 50*time.Millisecond, "Control must not wait for the silent socket")

	// Another station is served while the silent one is still draining.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		answerAccepted(ctx, t, other)
	}()
	t0 := time.Now()
	got, err := csms.Call(ctx, ho, gwResetMsg, gwReset{Type: "Soft"})
	require.NoError(t, err)
	require.Equal(t, "Accepted", got.Status)
	require.Less(t, time.Since(t0), 80*time.Millisecond, "another station was delayed")
	wg.Wait()

	select {
	case err := <-errc:
		require.ErrorIs(t, err, ocppj.ErrConnReplaced)
		require.Less(t, time.Since(start), 2*time.Second)
	case <-time.After(10 * time.Second):
		t.Fatal("silent call did not end")
	}
}
