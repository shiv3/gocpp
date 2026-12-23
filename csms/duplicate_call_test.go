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

// dupRig serves a 1.6 StartTransaction handler that takes 300 ms and counts its runs.
func dupRig(t *testing.T, opts ...csms.Option) (*websocket.Conn, *atomic.Int64, func()) {
	t.Helper()
	var runs atomic.Int64
	srv := csms.NewServer(append([]csms.Option{csms.WithSubProtocols("ocpp1.6")}, opts...)...)
	require.NoError(t, csms.On(srv, p16.StartTransaction,
		func(ctx context.Context, _ *csms.Conn, _ m16.StartTransactionRequest) (m16.StartTransactionResponse, error) {
			n := runs.Add(1)
			time.Sleep(300 * time.Millisecond)
			return m16.StartTransactionResponse{TransactionID: n, IDTagInfo: m16.IDTagInfo{Status: "Accepted"}}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP1", &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.NoError(t, err)
	return c, &runs, func() { _ = c.CloseNow(); ts.Close() }
}

const dupStart = `[2,"same-id","StartTransaction",{"connectorId":1,"idTag":"T","meterStart":0,"timestamp":"2026-01-01T00:00:00Z"}]`

func readFrames(t *testing.T, c *websocket.Conn, n int) [][]json.RawMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var out [][]json.RawMessage
	for i := 0; i < n; i++ {
		_, data, err := c.Read(ctx)
		require.NoError(t, err)
		var f []json.RawMessage
		require.NoError(t, json.Unmarshal(data, &f))
		out = append(out, f)
	}
	return out
}

// Without the option a retried CALL that reuses the id of one still in progress
// (allowed by OCPP 2.0.1 Part 4 §4.1.4 and OCPP-J 1.6 errata 3.1) runs the
// handler twice: two transactions for one start. This pins today's default.
func TestDuplicateCall_DefaultRunsTwice(t *testing.T) {
	c, runs, done := dupRig(t)
	defer done()
	ctx := context.Background()
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(dupStart)))
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(dupStart)))
	frames := readFrames(t, c, 2)
	require.EqualValues(t, 2, runs.Load())
	for _, f := range frames {
		require.Equal(t, "3", string(f[0]))
	}
}

// With WithRejectDuplicateCalls the duplicate is answered with a CALLERROR
// (OCPP 2.0.1 Part 4 §4.2.3: "an existing call with the same unique identifier
// is being handled already"), the handler runs once, and the id is free again
// once the first CALL was answered.
func TestDuplicateCall_RejectedWhileInProgress(t *testing.T) {
	c, runs, done := dupRig(t, csms.WithRejectDuplicateCalls())
	defer done()
	ctx := context.Background()
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(dupStart)))
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(dupStart)))
	frames := readFrames(t, c, 2)
	require.Equal(t, "4", string(frames[0][0]), "the duplicate is refused first")
	require.Equal(t, `"same-id"`, string(frames[0][1]))
	require.Equal(t, `"GenericError"`, string(frames[0][2]))
	require.Equal(t, "3", string(frames[1][0]), "then the original is answered")
	require.JSONEq(t, `{"transactionId":1,"idTagInfo":{"status":"Accepted"}}`, string(frames[1][2]))
	require.EqualValues(t, 1, runs.Load())

	time.Sleep(50 * time.Millisecond) // the id is released right after the answer is written
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(dupStart)))
	frames = readFrames(t, c, 1)
	require.Equal(t, "3", string(frames[0][0]), "an answered id may be handled again")
	require.EqualValues(t, 2, runs.Load())
}
