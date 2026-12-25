package csms_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/csms"
	m16 "github.com/shiv3/gocpp/v16/messages"
	p16 "github.com/shiv3/gocpp/v16/profiles"
	"github.com/stretchr/testify/require"
)

// The WebSocket library accepts a subprotocol case-insensitively and keeps the
// client's spelling. A charger offering "OCPP1.6" (seen in the field; OCPP-J
// 1.6 §3.1.2 names it "ocpp1.6") used to run with the version "OCPP1.6": 2.x
// error code spellings, OnVersion(V16) handlers skipped. It now maps to 1.6.
func TestSubprotocol_UpperCaseOfferRunsAsOCPP16(t *testing.T) {
	versions := make(chan ocppj.Version, 1)
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"))
	require.NoError(t, csms.OnVersion(srv, ocppj.V16, p16.Heartbeat,
		func(_ context.Context, c *csms.Conn, _ m16.HeartbeatRequest) (m16.HeartbeatResponse, error) {
			versions <- c.Version()
			return m16.HeartbeatResponse{CurrentTime: time.Unix(0, 0).UTC()}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP1", &websocket.DialOptions{Subprotocols: []string{"OCPP1.6"}})
	require.NoError(t, err)
	defer func() { _ = c.CloseNow() }()
	require.Equal(t, "OCPP1.6", resp.Header.Get("Sec-WebSocket-Protocol"), "the library echoes the offer")

	exchange := func(frame string) []json.RawMessage {
		require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(frame)))
		_, data, err := c.Read(ctx)
		require.NoError(t, err)
		var f []json.RawMessage
		require.NoError(t, json.Unmarshal(data, &f))
		return f
	}
	f := exchange(`[2,"h1","Heartbeat",{}]`)
	require.Equal(t, "3", string(f[0]), "the 1.6 handler ran")
	require.Equal(t, ocppj.V16, <-versions)

	// A malformed CALL is answered with the 1.6 spelling FormationViolation
	// (OCPP-J 1.6 §4.2.3), not the 2.x FormatViolation.
	f = exchange(`[2,"m1","Heartbeat"]`)
	require.Equal(t, "4", string(f[0]))
	require.Equal(t, `"FormationViolation"`, string(f[2]))
}
