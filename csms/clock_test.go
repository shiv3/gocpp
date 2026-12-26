package csms_test

import (
	"net/http"
	"sync/atomic"

	"context"
	"encoding/json"
	"github.com/shiv3/gocpp/core/auth"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/core/clock"
	"github.com/shiv3/gocpp/csms"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

var simNow = time.Date(2031, 3, 4, 5, 6, 7, 0, time.UTC)

// A gateway on a simulated clock answers Heartbeat with simulated time.
func TestWithClock_EdgeHeartbeatAnswersSimulatedTime(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simNow)
	r := newRig(t, []csms.Option{csms.WithEdgeHeartbeat(), csms.WithClock(clk), csms.WithWebSocketPingInterval(0), csms.WithWebSocketReadTimeout(0)}, nil)
	defer r.close()
	r.serve()
	c := dialRaw(t, r, "CP_SIM")
	defer func() { _ = c.CloseNow() }()

	hb := func(id string) edgeHBResp {
		arr := rawCall(t, c, `[2,"`+id+`","Heartbeat",{}]`)
		require.Equal(t, "3", string(arr[0]))
		var body edgeHBResp
		require.NoError(t, json.Unmarshal(arr[2], &body))
		return body
	}
	require.Equal(t, "2031-03-04T05:06:07Z", hb("h1").CurrentTime)
	clk.Advance(36*time.Hour + 5*time.Second)
	require.Equal(t, "2031-03-05T17:06:12Z", hb("h2").CurrentTime)
}

// A handler reads the server clock through NowFromContext, so BootNotification
// and Heartbeat answers carry simulated time.
func TestWithClock_HandlerNowFromContext(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simNow)
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"), csms.WithClock(clk),
		csms.WithWebSocketPingInterval(0), csms.WithWebSocketReadTimeout(0))
	require.Same(t, clock.Clock(clk), srv.Clock())
	require.NoError(t, csms.On(srv, edgeHBMsg, func(ctx context.Context, _ *csms.Conn, _ edgeHB) (edgeHBResp, error) {
		return edgeHBResp{CurrentTime: csms.NowFromContext(ctx).UTC().Format(time.RFC3339)}, nil
	}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP_1", &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.NoError(t, err)
	defer func() { _ = c.CloseNow() }()

	for i, want := range []string{"2031-03-04T05:06:07Z", "2031-03-04T06:06:07Z"} {
		if i == 1 {
			clk.Advance(time.Hour)
		}
		arr := rawCall(t, c, `[2,"h`+string(rune('1'+i))+`","Heartbeat",{}]`)
		var body edgeHBResp
		require.NoError(t, json.Unmarshal(arr[2], &body))
		require.Equal(t, want, body.CurrentTime)
	}
	// The session stamp follows the clock too.
	conn, ok := srv.Get("CP_1")
	require.True(t, ok)
	require.True(t, conn.Stats().ConnectedAt.Equal(simNow), "ConnectedAt %v", conn.Stats().ConnectedAt)
}

// Without WithClock the server answers in wall time, as before.
func TestWithClock_DefaultIsWallClock(t *testing.T) {
	srv := csms.NewServer()
	defer srv.Close()
	require.True(t, clock.IsReal(srv.Clock()))
	require.WithinDuration(t, time.Now(), csms.NowFromContext(context.Background()), time.Second)
}

// The gateway's auth-decision cache expires on the injected clock: an hour of
// simulated time costs no wall time and refreshes the decision.
func TestWithClock_GatewayAuthCacheExpiresOnClock(t *testing.T) {
	defer goleak.VerifyNone(t)
	clk := clock.NewManual(simNow)
	var decisions atomic.Int64
	r := newRig(t, []csms.Option{
		csms.WithClock(clk), csms.WithWebSocketPingInterval(0), csms.WithWebSocketReadTimeout(0),
		csms.WithGatewayAuthCache(csms.AuthCacheConfig{TTL: time.Hour, StaleIfError: time.Hour}),
	}, []csms.Option{csms.WithAuthenticator(auth.BasicAuth(func(cpID, pw string) (auth.Identity, error) {
		decisions.Add(1)
		return auth.Identity{CPID: cpID}, nil
	}))})
	defer r.close()
	r.serve()

	dial := func() {
		h := http.Header{}
		h.Set("Authorization", "Basic "+basic("CP_1", "secret"))
		c, _, err := websocket.Dial(context.Background(), r.url+"CP_1", &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}, HTTPHeader: h})
		require.NoError(t, err)
		_ = c.CloseNow()
	}
	dial()
	dial()
	require.EqualValues(t, 1, decisions.Load(), "second dial is served from the cache")
	clk.Advance(59 * time.Minute)
	dial()
	require.EqualValues(t, 1, decisions.Load())
	clk.Advance(2 * time.Minute)
	dial()
	require.EqualValues(t, 2, decisions.Load(), "TTL elapsed on the simulated clock: asked again")
}
