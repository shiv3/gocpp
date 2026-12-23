package cp_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/cp"
	"github.com/shiv3/gocpp/csms"
	"github.com/stretchr/testify/require"
)

type echoReq struct {
	Text string `json:"text"`
}
type echoResp struct {
	Status string `json:"status"`
	Text   string `json:"text,omitempty"`
}

var (
	cpToCSMS = ocppj.Message[echoReq, echoResp]{Action: "DataTransfer", Direction: ocppj.SentByCP}
	csmsToCP = ocppj.Message[echoReq, echoResp]{Action: "ClearCache", Direction: ocppj.SentByCSMS}
)

type rig struct {
	srv    *csms.Server
	client *cp.Client
	ctx    context.Context
}

func newRig(t *testing.T, id string, opts ...cp.Option) *rig {
	t.Helper()
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); srv.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	client := cp.NewClient(id, "ws"+ts.URL[len("http"):]+"/ocpp/"+id, append([]cp.Option{cp.WithSubProtocols("ocpp1.6")}, opts...)...)
	t.Cleanup(client.Close)
	return &rig{srv: srv, client: client, ctx: ctx}
}

func (r *rig) connect(t *testing.T, id string) *csms.Conn {
	t.Helper()
	require.NoError(t, r.client.Connect(r.ctx))
	var conn *csms.Conn
	require.Eventually(t, func() bool { c, ok := r.srv.Get(id); conn = c; return ok }, 5*time.Second, 5*time.Millisecond)
	return conn
}

func TestClientConnectionState(t *testing.T) {
	r := newRig(t, "CP_S")
	require.False(t, r.client.IsConnected())
	require.Equal(t, "", r.client.NegotiatedProtocol(), "no protocol before the handshake")

	r.connect(t, "CP_S")
	require.True(t, r.client.IsConnected())
	require.Equal(t, "ocpp1.6", r.client.NegotiatedProtocol())

	r.client.Close()
	require.False(t, r.client.IsConnected())
	require.Equal(t, "", r.client.NegotiatedProtocol())
}

func TestCallTypedRoundTripAndErrors(t *testing.T) {
	r := newRig(t, "CP_C")
	require.NoError(t, csms.On(r.srv, cpToCSMS, func(_ context.Context, c *csms.Conn, req echoReq) (echoResp, error) {
		switch req.Text {
		case "boom":
			return echoResp{}, ocppj.NewCallError(ocppj.ErrorCodeNotSupported, "no thanks", nil)
		default:
			return echoResp{Status: "Accepted", Text: strings.ToUpper(req.Text)}, nil
		}
	}))

	// Not connected: Call fails without touching the network.
	_, err := cp.Call(r.ctx, r.client, cpToCSMS, echoReq{Text: "x"})
	require.ErrorIs(t, err, ocppj.ErrNotConnected)

	r.connect(t, "CP_C")
	resp, err := cp.Call(r.ctx, r.client, cpToCSMS, echoReq{Text: "hello"})
	require.NoError(t, err)
	require.Equal(t, echoResp{Status: "Accepted", Text: "HELLO"}, resp)

	_, err = cp.Call(r.ctx, r.client, cpToCSMS, echoReq{Text: "boom"})
	var ce *ocppj.CallError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, ocppj.ErrorCodeNotSupported, ce.Code)
	require.Equal(t, "no thanks", ce.Description)

	// Direction is enforced before anything is sent (OCPP-J: CP may not call a CSMS-originated action).
	_, err = cp.Call(r.ctx, r.client, csmsToCP, echoReq{})
	require.ErrorIs(t, err, ocppj.ErrInvalidDirection)

	// A response that does not fit the typed struct is reported as a decode failure, not a panic.
	csms.OnAny(r.srv, func(_ context.Context, _ *csms.Conn, action string, _ []byte) ([]byte, error) {
		return []byte(`{"status": 5}`), nil
	})
	_, err = cp.Call(r.ctx, r.client, ocppj.Message[echoReq, echoResp]{Action: "Foo", Direction: ocppj.SentByCP}, echoReq{})
	require.ErrorContains(t, err, "unmarshal response")
}

func TestCallAsyncAndRawAsync(t *testing.T) {
	r := newRig(t, "CP_A")
	require.NoError(t, csms.On(r.srv, cpToCSMS, func(_ context.Context, _ *csms.Conn, req echoReq) (echoResp, error) {
		if req.Text == "fail" {
			return echoResp{}, ocppj.NewCallError(ocppj.ErrorCodeInternalError, "bad", nil)
		}
		return echoResp{Status: "Accepted", Text: req.Text}, nil
	}))

	cb := func(ch chan<- struct {
		resp echoResp
		err  error
	}) func(echoResp, error) {
		return func(resp echoResp, err error) {
			ch <- struct {
				resp echoResp
				err  error
			}{resp, err}
		}
	}
	type result = struct {
		resp echoResp
		err  error
	}

	// Without a connection both forms refuse synchronously and never call back.
	var called atomic.Bool
	require.ErrorIs(t, cp.CallAsync(r.ctx, r.client, cpToCSMS, echoReq{}, func(echoResp, error) { called.Store(true) }), ocppj.ErrNotConnected)
	require.ErrorIs(t, cp.CallRawAsync(r.ctx, r.client, "DataTransfer", []byte(`{}`), func([]byte, error) { called.Store(true) }), ocppj.ErrNotConnected)
	require.False(t, called.Load())

	r.connect(t, "CP_A")

	// wrong direction is refused before queueing
	require.ErrorIs(t, cp.CallAsync(r.ctx, r.client, csmsToCP, echoReq{}, func(echoResp, error) { called.Store(true) }), ocppj.ErrInvalidDirection)

	done := make(chan result, 1)
	require.NoError(t, cp.CallAsync(r.ctx, r.client, cpToCSMS, echoReq{Text: "async"}, cb(done)))
	got := <-done
	require.NoError(t, got.err)
	require.Equal(t, echoResp{Status: "Accepted", Text: "async"}, got.resp)

	require.NoError(t, cp.CallAsync(r.ctx, r.client, cpToCSMS, echoReq{Text: "fail"}, cb(done)))
	got = <-done
	var ce *ocppj.CallError
	require.ErrorAs(t, got.err, &ce)
	require.Equal(t, ocppj.ErrorCodeInternalError, ce.Code)
	require.Equal(t, echoResp{}, got.resp, "the zero value accompanies an error")

	rawDone := make(chan []byte, 1)
	require.NoError(t, cp.CallRawAsync(r.ctx, r.client, "DataTransfer", []byte(`{"text":"raw"}`), func(b []byte, err error) {
		require.NoError(t, err)
		rawDone <- b
	}))
	require.JSONEq(t, `{"status":"Accepted","text":"raw"}`, string(<-rawDone))
}

func TestOnDecodeAndHandlerErrorsBecomeCallErrors(t *testing.T) {
	r := newRig(t, "CP_O")
	var calls atomic.Int32
	require.NoError(t, cp.On(r.client, csmsToCP, func(_ context.Context, req echoReq) (echoResp, error) {
		calls.Add(1)
		if req.Text == "err" {
			return echoResp{}, ocppj.NewCallError(ocppj.ErrorCodeSecurityError, "denied", nil)
		}
		return echoResp{Status: "Accepted", Text: req.Text}, nil
	}))
	conn := r.connect(t, "CP_O")

	out, err := csms.CallRaw(r.ctx, conn, "ClearCache", []byte(`{"text":"ok"}`))
	require.NoError(t, err)
	require.JSONEq(t, `{"status":"Accepted","text":"ok"}`, string(out))

	// A property of the wrong JSON type: TypeConstraintViolation (OCPP-J 4.2.3), handler not run.
	before := calls.Load()
	_, err = csms.CallRaw(r.ctx, conn, "ClearCache", []byte(`{"text":5}`))
	var ce *ocppj.CallError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, ocppj.ErrorCodeTypeConstraintViolation, ce.Code)
	require.Equal(t, before, calls.Load(), "the handler must not run for an undecodable payload")

	// The payload itself is not an object: structural, FormationViolation.
	_, err = csms.CallRaw(r.ctx, conn, "ClearCache", []byte(`[1]`))
	require.ErrorAs(t, err, &ce)
	require.Equal(t, ocppj.ErrorCodeFormationViolation, ce.Code)

	// An error the handler returns is passed through unchanged.
	_, err = csms.CallRaw(r.ctx, conn, "ClearCache", []byte(`{"text":"err"}`))
	require.ErrorAs(t, err, &ce)
	require.Equal(t, ocppj.ErrorCodeSecurityError, ce.Code)
	require.Equal(t, "denied", ce.Description)

	// An action nobody registered: NotImplemented (OCPP-J 4.2.3).
	_, err = csms.CallRaw(r.ctx, conn, "Nope", []byte(`{}`))
	require.ErrorAs(t, err, &ce)
	require.Equal(t, ocppj.ErrorCodeNotImplemented, ce.Code)
}

func TestHandshakeErrorFromRefusedUpgrade(t *testing.T) {
	tests := []struct {
		status    int
		temporary bool
	}{
		{http.StatusUnauthorized, false},
		{http.StatusForbidden, false},
		{http.StatusNotFound, false},
		{http.StatusRequestTimeout, true},
		{http.StatusTooEarly, true},
		{http.StatusTooManyRequests, true},
		{http.StatusInternalServerError, true},
		{http.StatusServiceUnavailable, true},
		{http.StatusBadRequest, false},
	}
	for _, tc := range tests {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "7")
				w.WriteHeader(tc.status)
			}))
			defer ts.Close()
			client := cp.NewClient("CP_H", "ws"+ts.URL[len("http"):], cp.WithSubProtocols("ocpp1.6"))
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := client.Connect(ctx)
			require.Error(t, err)

			he, ok := cp.AsHandshakeError(err)
			require.True(t, ok)
			require.Equal(t, tc.status, he.StatusCode)
			require.Equal(t, tc.temporary, he.Temporary())
			require.Equal(t, "7", he.Header.Get("Retry-After"))
			require.NotNil(t, errors.Unwrap(he), "Unwrap exposes the dial error")
			require.Equal(t, he.Err.Error(), he.Error())
			require.False(t, client.IsConnected())
		})
	}

	// A failure without an HTTP response (connection refused) is not a HandshakeError.
	ts := httptest.NewServer(http.NotFoundHandler())
	url := "ws" + ts.URL[len("http"):]
	ts.Close()
	err := cp.NewClient("CP_H", url).Connect(context.Background())
	require.Error(t, err)
	_, ok := cp.AsHandshakeError(err)
	require.False(t, ok)
}

func TestConnDoneIsNilOutsideAHandler(t *testing.T) {
	require.Nil(t, cp.ConnDone(context.Background()))
}
