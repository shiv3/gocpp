package cp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

// Close running between connect and the serve loop (here from the OnConnect
// callback, which runs on Run's goroutine before the loop starts) must not
// crash Run with a nil connection.
func TestRunSurvivesCloseFromOnConnect(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"ocpp1.6"}})
		if err != nil {
			return
		}
		_, _, _ = c.Read(r.Context())
		_ = c.CloseNow()
	}))
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var client *Client
	client = NewClient("CP_1", "ws"+strings.TrimPrefix(ts.URL, "http"),
		WithReconnectBackoff(time.Millisecond, time.Millisecond, 0),
		WithOnConnect(func() {
			client.Close()
			cancel()
		}),
	)
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		_ = client.Run(ctx)
	}()
	select {
	case p := <-done:
		require.Nil(t, p, "Run panicked")
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
}
