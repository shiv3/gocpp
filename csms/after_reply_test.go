package csms_test

import (
	"context"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/core/observability"
	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/csms"
	m16 "github.com/shiv3/gocpp/v16/messages"
	p16 "github.com/shiv3/gocpp/v16/profiles"
	"github.com/stretchr/testify/require"
)

// The CALLRESULT of BootNotification must precede the GetConfiguration CALL the
// handler schedules with AfterReply, both on the socket and in the frame
// observer; a handler error runs no callback.
func TestAfterReply_CallResultPrecedesFollowUpCall(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	obs := func(_ context.Context, ev observability.FrameEvent) {
		if ev.Direction != observability.FrameOut {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch ev.Type {
		case ocppj.CallResult:
			seen = append(seen, "CALLRESULT")
		case ocppj.Call:
			seen = append(seen, "CALL:"+ev.Action)
		}
	}
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"), csms.WithFrameObserver(obs))
	require.NoError(t, csms.On(srv, p16.BootNotification,
		func(ctx context.Context, c *csms.Conn, req m16.BootNotificationRequest) (m16.BootNotificationResponse, error) {
			if req.ChargePointModel == "bad" {
				require.True(t, csms.AfterReply(ctx, func(context.Context) { t.Error("callback ran after a handler error") }))
				return m16.BootNotificationResponse{}, ocppj.NewCallError(ocppj.ErrorCodeInternalError, "no", nil)
			}
			require.True(t, csms.AfterReply(ctx, func(ctx context.Context) {
				_, _ = csms.Call(ctx, c, p16.GetConfiguration, m16.GetConfigurationRequest{})
			}))
			return m16.BootNotificationResponse{CurrentTime: time.Unix(0, 0).UTC(), Interval: 5, Status: "Accepted"}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP1", &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.NoError(t, err)
	defer func() { _ = c.Close(websocket.StatusNormalClosure, "") }()

	// Handler error first: the CALLERROR arrives and no follow-up call follows.
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`[2,"e1","BootNotification",{"chargePointModel":"bad","chargePointVendor":"V"}]`)))
	_, data, err := c.Read(ctx)
	require.NoError(t, err)
	require.Contains(t, string(data), `[4,"e1"`)

	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`[2,"b1","BootNotification",{"chargePointModel":"M","chargePointVendor":"V"}]`)))
	_, data, err = c.Read(ctx)
	require.NoError(t, err)
	require.Contains(t, string(data), `[3,"b1"`, "CALLRESULT first")
	_, data, err = c.Read(ctx)
	require.NoError(t, err)
	require.Contains(t, string(data), `"GetConfiguration"`, "then the scheduled CALL")

	// The observer runs right after the write returns, so the peer can read the
	// frame before it has been recorded.
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(seen) == 2
	}, 2*time.Second, 5*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"CALLRESULT", "CALL:GetConfiguration"}, seen)
}

func TestAfterReply_OutsideHandler(t *testing.T) {
	require.False(t, csms.AfterReply(context.Background(), func(context.Context) {}))
}

// ReplyDone runs exactly once on every outcome of a handled CALL, and its
// written flag says whether the CALLRESULT went out. When it runs after a
// written reply, the peer can read that reply.
func TestReplyDone_RunsOnEveryOutcome(t *testing.T) {
	type done struct {
		model   string
		written bool
	}
	var mu sync.Mutex
	var got []done
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"))
	require.NoError(t, csms.On(srv, p16.BootNotification,
		func(ctx context.Context, c *csms.Conn, req m16.BootNotificationRequest) (m16.BootNotificationResponse, error) {
			model := req.ChargePointModel
			require.True(t, csms.ReplyDone(ctx, func(written bool) {
				mu.Lock()
				got = append(got, done{model, written})
				mu.Unlock()
			}))
			if model == "bad" {
				return m16.BootNotificationResponse{}, ocppj.NewCallError(ocppj.ErrorCodeInternalError, "no", nil)
			}
			return m16.BootNotificationResponse{CurrentTime: time.Unix(0, 0).UTC(), Interval: 5, Status: "Accepted"}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP1", &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.NoError(t, err)
	defer func() { _ = c.Close(websocket.StatusNormalClosure, "") }()

	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`[2,"e1","BootNotification",{"chargePointModel":"bad","chargePointVendor":"V"}]`)))
	_, data, err := c.Read(ctx)
	require.NoError(t, err)
	require.Contains(t, string(data), `[4,"e1"`)
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`[2,"b1","BootNotification",{"chargePointModel":"M","chargePointVendor":"V"}]`)))
	_, data, err = c.Read(ctx)
	require.NoError(t, err)
	require.Contains(t, string(data), `[3,"b1"`)

	require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(got) == 2 }, 2*time.Second, 5*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []done{{"bad", false}, {"M", true}}, got)
}

// A ReplyDone callback is not lost when the connection is gone by the time the
// handler returns, and it sees written == false.
func TestReplyDone_RunsWhenTheConnectionEnded(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	res := make(chan bool, 1)
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"))
	require.NoError(t, csms.On(srv, p16.BootNotification,
		func(ctx context.Context, c *csms.Conn, req m16.BootNotificationRequest) (m16.BootNotificationResponse, error) {
			require.True(t, csms.ReplyDone(ctx, func(written bool) { res <- written }))
			close(started)
			<-release
			return m16.BootNotificationResponse{CurrentTime: time.Unix(0, 0).UTC(), Interval: 5, Status: "Accepted"}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP1", &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.NoError(t, err)
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`[2,"b1","BootNotification",{"chargePointModel":"M","chargePointVendor":"V"}]`)))
	<-started
	require.NoError(t, c.CloseNow())
	time.Sleep(200 * time.Millisecond) // the server notices the close
	close(release)
	select {
	case written := <-res:
		require.False(t, written)
	case <-time.After(3 * time.Second):
		t.Fatal("ReplyDone did not run after the connection ended")
	}
}

func TestReplyDone_OutsideHandler(t *testing.T) {
	require.False(t, csms.ReplyDone(context.Background(), func(bool) {}))
}
