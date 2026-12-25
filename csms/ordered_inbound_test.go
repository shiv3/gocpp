package csms_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/csms"
	m16 "github.com/shiv3/gocpp/v16/messages"
	p16 "github.com/shiv3/gocpp/v16/profiles"
	"github.com/stretchr/testify/require"
)

// orderRig serves 1.6 StatusNotification: connector 1 takes 300 ms, every
// other connector answers at once. It records how many handlers overlap.
func orderRig(t *testing.T, opts ...csms.Option) (*websocket.Conn, *atomic.Int64, func()) {
	t.Helper()
	var running, maxRunning atomic.Int64
	srv := csms.NewServer(append([]csms.Option{csms.WithSubProtocols("ocpp1.6")}, opts...)...)
	require.NoError(t, csms.On(srv, p16.StatusNotification,
		func(_ context.Context, _ *csms.Conn, req m16.StatusNotificationRequest) (m16.StatusNotificationResponse, error) {
			n := running.Add(1)
			defer running.Add(-1)
			for {
				m := maxRunning.Load()
				if n <= m || maxRunning.CompareAndSwap(m, n) {
					break
				}
			}
			if req.ConnectorID == 1 {
				time.Sleep(300 * time.Millisecond)
			}
			return m16.StatusNotificationResponse{}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP1", &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.NoError(t, err)
	return c, &maxRunning, func() { _ = c.CloseNow(); ts.Close() }
}

// sendTwo writes two StatusNotification CALLs back to back (the second as a
// peer would after its own call timeout, OCPP 2.0.1 Part 4 §4.1.1 / OCPP-J 1.6
// §4.1.1) and returns the message ids of the answers in the order received.
func sendTwo(t *testing.T, c *websocket.Conn) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, f := range []string{
		`[2,"slow","StatusNotification",{"connectorId":1,"errorCode":"NoError","status":"Charging"}]`,
		`[2,"fast","StatusNotification",{"connectorId":2,"errorCode":"NoError","status":"Available"}]`,
	} {
		require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(f)))
	}
	var ids []string
	for i := 0; i < 2; i++ {
		_, data, err := c.Read(ctx)
		require.NoError(t, err)
		var f []json.RawMessage
		require.NoError(t, json.Unmarshal(data, &f))
		require.Equal(t, "3", string(f[0]))
		var id string
		require.NoError(t, json.Unmarshal(f[1], &id))
		ids = append(ids, id)
	}
	return ids
}

// Default: handlers of one connection run concurrently, so the later CALL is
// answered first. This pins today's default.
func TestOrderedInbound_DefaultOvertakes(t *testing.T) {
	c, _, done := orderRig(t)
	defer done()
	require.Equal(t, []string{"fast", "slow"}, sendTwo(t, c))
}

// WithOrderedInbound: one handler at a time, answers in arrival order.
func TestOrderedInbound_OneAtATimeInArrivalOrder(t *testing.T) {
	c, maxRunning, done := orderRig(t, csms.WithOrderedInbound())
	defer done()
	require.Equal(t, []string{"slow", "fast"}, sendTwo(t, c))
	require.EqualValues(t, 1, maxRunning.Load())
}
