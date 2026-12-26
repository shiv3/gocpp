package csms_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/core/auth"
	"github.com/shiv3/gocpp/core/observability"
	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/csms"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

type authHook func(cpID string)

func (h authHook) Authenticate(_ *http.Request, cpID string) (auth.Identity, error) {
	h(cpID)
	return auth.Identity{CPID: cpID}, nil
}

// A station answers the CSMS's CALL and reconnects at once (a Reset). The answer
// is on the old socket but the old connection's reader has not got to it when the
// new connection with the same id arrives. The call must complete with the
// answer, not fail with ErrConnReplaced.
//
// The reader is held in the frame observer, which runs inline on it just before
// the frame resolves the pending call: that is the state of a slow reader with
// the frame already received. The new connection's authenticator signals its
// arrival and the reader is released shortly after.
func TestReplace_AnswerAlreadyReceivedIsNotLost(t *testing.T) {
	defer goleak.VerifyNone(t)
	const holdFor = 30 * time.Millisecond

	arrived := make(chan struct{})
	var once sync.Once
	hold := make(chan struct{}) // closed to let the old reader go on
	gotResult := make(chan struct{}, 1)
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"),
		csms.WithWebSocketPingInterval(0), csms.WithWebSocketReadTimeout(0),
		csms.WithAuthenticator(authHook(func(string) {
			// The first connection is the station before the reset; the second one
			// is the new connection: release the old reader a moment after it.
			select {
			case <-gotResult:
				once.Do(func() { close(arrived); time.AfterFunc(holdFor, func() { close(hold) }) })
			default:
			}
		})),
		csms.WithFrameObserver(func(_ context.Context, ev observability.FrameEvent) {
			if ev.Direction == observability.FrameIn && ev.Type == ocppj.CallResult {
				gotResult <- struct{}{}
				<-hold
			}
		}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	url := "ws" + ts.URL[len("http"):] + "/ocpp/CP_RESET"
	old, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.NoError(t, err)
	defer func() { _ = old.CloseNow() }()
	require.Eventually(t, func() bool { _, ok := srv.Get("CP_RESET"); return ok }, 5*time.Second, time.Millisecond)
	conn, _ := srv.Get("CP_RESET")

	type res struct {
		p   []byte
		err error
	}
	out := make(chan res, 1)
	go func() {
		p, err := csms.CallRaw(ctx, conn, "Reset", []byte(`{"type":"Hard"}`))
		out <- res{p, err}
	}()

	// The station answers, then reconnects without waiting for anything.
	_, data, err := old.Read(ctx)
	require.NoError(t, err)
	var arr []json.RawMessage
	require.NoError(t, json.Unmarshal(data, &arr))
	require.NoError(t, old.Write(ctx, websocket.MessageText, []byte(`[3,`+string(arr[1])+`,{"status":"Accepted"}]`)))
	<-gotResult // the old reader holds the frame
	gotResult <- struct{}{}
	fresh, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.NoError(t, err)
	defer func() { _ = fresh.CloseNow() }()

	select {
	case r := <-out:
		require.NoError(t, r.err, "the answer had already arrived on the old socket")
		require.JSONEq(t, `{"status":"Accepted"}`, string(r.p))
	case <-time.After(10 * time.Second):
		t.Fatal("call did not complete")
	}
	<-arrived
}

// An old socket that never answers does not hold the new connection back for
// more than the drain bound.
func TestReplace_UnresponsiveOldSocketDelaysNewOnlyBriefly(t *testing.T) {
	defer goleak.VerifyNone(t)
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"),
		csms.WithWebSocketPingInterval(0), csms.WithWebSocketReadTimeout(0))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	url := "ws" + ts.URL[len("http"):] + "/ocpp/CP_MUTE"
	old, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.NoError(t, err)
	defer func() { _ = old.CloseNow() }()
	require.Eventually(t, func() bool { _, ok := srv.Get("CP_MUTE"); return ok }, 5*time.Second, time.Millisecond)
	conn, _ := srv.Get("CP_MUTE")

	errc := make(chan error, 1)
	go func() {
		_, err := csms.CallRaw(ctx, conn, "Reset", []byte(`{"type":"Hard"}`))
		errc <- err
	}()
	_, _, err = old.Read(ctx) // the station got the CALL and stays silent
	require.NoError(t, err)

	start := time.Now()
	fresh, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.NoError(t, err)
	defer func() { _ = fresh.CloseNow() }()
	require.Less(t, time.Since(start), 2*time.Second, "new connection waited far longer than the drain bound")
	select {
	case err := <-errc:
		require.ErrorIs(t, err, ocppj.ErrConnReplaced, "no answer ever came: the call fails as replaced")
	case <-time.After(10 * time.Second):
		t.Fatal("call did not end")
	}
}
