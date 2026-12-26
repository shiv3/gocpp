package octrace

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/core/observability"
	"github.com/shiv3/gocpp/csms"
	"github.com/stretchr/testify/require"
)

// A station that answers the CSMS's CALL at once must not produce a trace in
// which the CALLRESULT precedes its CALL (that would leave the result without an
// action, because the writer learns the action from the CALL). The recording
// observer is slowed on outbound frames so the answer is always already back
// when the sender reports.
func TestTraceKeepsCallBeforeResult(t *testing.T) {
	var buf bytes.Buffer
	obs := NewObserver(NewWriter(&buf), 0)
	inner := obs.FrameObserver()
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"),
		csms.WithFrameObserver(func(ctx context.Context, ev observability.FrameEvent) {
			if ev.Direction == observability.FrameOut {
				time.Sleep(300 * time.Microsecond)
			}
			inner(ctx, ev)
		}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP_ORDER", &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.NoError(t, err)
	defer func() { _ = ws.CloseNow() }()
	go func() { // the station: answer every CALL immediately
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var arr []json.RawMessage
			if json.Unmarshal(data, &arr) == nil && len(arr) >= 2 {
				_ = ws.Write(ctx, websocket.MessageText, []byte(`[3,`+string(arr[1])+`,{"status":"Accepted"}]`))
			}
		}
	}()
	require.Eventually(t, func() bool { _, ok := srv.Get("CP_ORDER"); return ok }, 5*time.Second, 5*time.Millisecond)
	conn, _ := srv.Get("CP_ORDER")

	const n = 150
	for range n {
		_, err := csms.CallRaw(ctx, conn, "SetChargingProfile", []byte(`{"connectorId":1}`))
		require.NoError(t, err)
	}
	srv.Close()
	require.NoError(t, obs.Close())

	seen := map[string]bool{}
	results := 0
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var r struct {
			Direction, MessageType, MessageID, Action string
		}
		require.NoError(t, json.Unmarshal([]byte(line), &r))
		switch r.MessageType {
		case "CALL":
			seen[r.MessageID] = true
		case "CALLRESULT":
			results++
			require.True(t, seen[r.MessageID], "result %s recorded before its call", r.MessageID)
			require.Equal(t, "SetChargingProfile", r.Action, "result %s lost its action", r.MessageID)
		}
	}
	require.Equal(t, n, results)
}
