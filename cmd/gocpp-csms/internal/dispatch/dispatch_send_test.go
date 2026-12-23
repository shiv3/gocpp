package dispatch_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/actions"
	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/dispatch"
	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/cp"
	"github.com/shiv3/gocpp/csms"
	"github.com/stretchr/testify/require"
)

type cmdRig struct {
	d   *dispatch.Dispatcher
	srv *csms.Server
}

// newCmdRig connects one OCPP 1.6 charge point "CP1" whose catch-all handler
// answers Reset with Accepted and every other action with a CALLERROR.
func newCmdRig(t *testing.T, timeout time.Duration) *cmdRig {
	t.Helper()
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); srv.Close() })

	client := cp.NewClient("CP1", "ws"+ts.URL[len("http"):]+"/ocpp/CP1", cp.WithSubProtocols("ocpp1.6"))
	cp.OnAny(client, func(_ context.Context, action string, _ []byte) ([]byte, error) {
		if action == "Reset" {
			return []byte(`{"status":"Accepted"}`), nil
		}
		return nil, ocppj.NewCallError(ocppj.ErrorCodeNotSupported, "not today", nil)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	require.NoError(t, client.Connect(ctx))
	t.Cleanup(client.Close)
	require.Eventually(t, func() bool { _, ok := srv.Get("CP1"); return ok }, 5*time.Second, 5*time.Millisecond)

	schemas, err := actions.Schemas()
	require.NoError(t, err)
	return &cmdRig{d: dispatch.New(srv.Get, schemas, timeout), srv: srv}
}

func TestSend(t *testing.T) {
	r := newCmdRig(t, 5*time.Second)
	ctx := context.Background()

	resp, err := r.d.Send(ctx, "CP1", "Reset", json.RawMessage(`{"type":"Soft"}`))
	require.NoError(t, err)
	require.JSONEq(t, `{"status":"Accepted"}`, string(resp))

	// A blank payload is sent as an empty object (ClearCache has no fields).
	_, err = r.d.Send(ctx, "CP1", "ClearCache", json.RawMessage("  "))
	var ce *ocppj.CallError
	require.ErrorAs(t, err, &ce, "the charge point answered with a CALLERROR, which is returned as is")
	require.Equal(t, ocppj.ErrorCodeNotSupported, ce.Code)

	// Nothing is sent when the command is refused: *Error with the HTTP status to use.
	var refused *dispatch.Error
	_, err = r.d.Send(ctx, "GHOST", "Reset", json.RawMessage(`{"type":"Soft"}`))
	require.ErrorAs(t, err, &refused)
	require.Equal(t, http.StatusNotFound, refused.Status)
	require.Contains(t, refused.Msg, "GHOST")

	_, err = r.d.Send(ctx, "CP1", "Reset", json.RawMessage(`{"type":"Sideways"}`))
	require.ErrorAs(t, err, &refused)
	require.Equal(t, http.StatusBadRequest, refused.Status)

	_, err = r.d.Send(ctx, "CP1", "BootNotification", json.RawMessage(`{}`))
	require.ErrorAs(t, err, &refused)
	require.Equal(t, http.StatusBadRequest, refused.Status, "a charge point action cannot be sent as a command")
}

func TestSendHonoursTheCallerContext(t *testing.T) {
	r := newCmdRig(t, 5*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.d.Send(ctx, "CP1", "Reset", json.RawMessage(`{"type":"Soft"}`))
	require.Error(t, err)
	var refused *dispatch.Error
	require.NotErrorAs(t, err, &refused, "a cancelled call is a transport failure, not a refused command")
}

func post(t *testing.T, h http.Handler, method, body string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, "/command", strings.NewReader(body)))
	var out map[string]any
	if w.Body.Len() > 0 {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())
	}
	return w.Code, out
}

func TestHandlerStatusMapping(t *testing.T) {
	r := newCmdRig(t, 5*time.Second)
	h := r.d.Handler()

	tests := []struct {
		name       string
		method     string
		body       string
		wantStatus int
		wantOK     bool
		wantCode   string
		wantErr    string
	}{
		{"accepted command", http.MethodPost, `{"cpId":"CP1","action":"Reset","payload":{"type":"Hard"}}`, 200, true, "", ""},
		{"flat legacy shape", http.MethodPost, `{"cpId":"CP1","action":"Reset","type":"Soft"}`, 200, true, "", ""},
		{"CALLERROR is ok:false with its code", http.MethodPost, `{"cpId":"CP1","action":"ClearCache"}`, 200, false, "NotSupported", "not today"},
		{"unknown charge point", http.MethodPost, `{"cpId":"NOPE","action":"Reset","payload":{"type":"Soft"}}`, 404, false, "", "not connected"},
		{"schema-invalid payload", http.MethodPost, `{"cpId":"CP1","action":"Reset","payload":{"type":"X"}}`, 400, false, "", "does not match"},
		{"malformed JSON", http.MethodPost, `{`, 400, false, "", "decode command"},
		{"missing cpId", http.MethodPost, `{"action":"Reset"}`, 400, false, "", "cpId is required"},
		{"wrong method", http.MethodGet, ``, 405, false, "", "method not allowed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, out := post(t, h, tc.method, tc.body)
			require.Equal(t, tc.wantStatus, status)
			require.Equal(t, tc.wantOK, out["ok"])
			if tc.wantCode != "" {
				require.Equal(t, tc.wantCode, out["errorCode"])
			}
			if tc.wantErr != "" {
				require.Contains(t, out["error"], tc.wantErr)
			}
			if tc.wantOK {
				require.Equal(t, "Accepted", out["result"].(map[string]any)["status"])
			}
		})
	}
}

func TestHandlerRejectsOversizedBody(t *testing.T) {
	r := newCmdRig(t, 5*time.Second)
	big := `{"cpId":"CP1","action":"Reset","payload":{"type":"Soft","pad":"` + strings.Repeat("x", 2<<20) + `"}}`
	status, out := post(t, r.d.Handler(), http.MethodPost, big)
	require.Equal(t, http.StatusBadRequest, status)
	require.Contains(t, out["error"], "read command")
}

func TestWriteSendError(t *testing.T) {
	w := httptest.NewRecorder()
	dispatch.WriteSendError(w, &dispatch.Error{Status: 418, Msg: "teapot"})
	require.Equal(t, 418, w.Code)
	require.JSONEq(t, `{"ok":false,"error":"teapot"}`, w.Body.String())

	w = httptest.NewRecorder()
	dispatch.WriteSendError(w, context.DeadlineExceeded)
	require.Equal(t, 200, w.Code, "a failure after sending is reported in the body, not by status")
	require.JSONEq(t, `{"ok":false,"error":"context deadline exceeded"}`, w.Body.String())

	w = httptest.NewRecorder()
	dispatch.WriteSendError(w, ocppj.NewCallError(ocppj.ErrorCodeSecurityError, "no", nil))
	require.Equal(t, 200, w.Code)
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Equal(t, "SecurityError", out["errorCode"])
}
