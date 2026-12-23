package csms_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/csms"
	m201 "github.com/shiv3/gocpp/v201/messages"
	p201 "github.com/shiv3/gocpp/v201/profiles"
	"github.com/stretchr/testify/require"
)

// OCPP 2.0.1 Part 2 §2.1 (dateTime): "The number of decimal places SHALL NOT
// exceed the maximum of 3". A default 2.0.1 server answering with time.Now()
// in a local zone used to write nine digits and the local offset.
func TestWire_V201DateTimeHasAtMostThreeDigitsInUTC(t *testing.T) {
	jst := time.FixedZone("JST", 9*3600)
	now := time.Date(2026, 12, 24, 1, 59, 24, 910451465, jst)
	srv := csms.NewServer(csms.WithSubProtocols("ocpp2.0.1"))
	require.NoError(t, csms.On(srv, p201.Heartbeat,
		func(context.Context, *csms.Conn, m201.HeartbeatRequest) (m201.HeartbeatResponse, error) {
			return m201.HeartbeatResponse{CurrentTime: now}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP1", &websocket.DialOptions{Subprotocols: []string{"ocpp2.0.1"}})
	require.NoError(t, err)
	defer func() { _ = c.Close(websocket.StatusNormalClosure, "") }()

	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`[2,"h1","Heartbeat",{}]`)))
	_, data, err := c.Read(ctx)
	require.NoError(t, err)
	var frame []json.RawMessage
	require.NoError(t, json.Unmarshal(data, &frame))
	require.Len(t, frame, 3)
	require.JSONEq(t, `{"currentTime":"2026-12-23T16:59:24.91Z"}`, string(frame[2]))
}
