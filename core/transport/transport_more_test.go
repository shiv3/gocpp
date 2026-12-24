package transport_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/core/transport"
)

func TestCloseErrorTextAndNormal(t *testing.T) {
	tests := []struct {
		name    string
		err     transport.CloseError
		text    string
		isNorml bool
	}{
		{"normal without reason", transport.CloseError{Code: transport.StatusNormalClosure}, "websocket closed: status 1000", true},
		{"going away", transport.CloseError{Code: transport.StatusGoingAway, Reason: "bye"}, "websocket closed: status 1001 (bye)", true},
		{"no status received", transport.CloseError{Code: transport.StatusNoStatusReceived}, "websocket closed: status 1005", true},
		{"protocol error is not normal", transport.CloseError{Code: transport.StatusProtocolError, Reason: "x"}, "websocket closed: status 1002 (x)", false},
		{"abnormal 1006", transport.CloseError{Code: transport.StatusAbnormalClosure}, "websocket closed: status 1006", false},
		{"service restart is not normal", transport.CloseError{Code: transport.StatusServiceRestart}, "websocket closed: status 1012", false},
		{"too big", transport.CloseError{Code: 1009}, "websocket closed: status 1009", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.err.Error(); got != tc.text {
				t.Errorf("Error() = %q, want %q", got, tc.text)
			}
			if got := tc.err.Normal(); got != tc.isNorml {
				t.Errorf("Normal() = %v, want %v", got, tc.isNorml)
			}
		})
	}
}

type coded struct{}

func (coded) Error() string { return "coded" }
func (coded) CloseCode() (transport.StatusCode, string) {
	return transport.StatusPolicyViolation, "why"
}

func TestAsCloseErrorSources(t *testing.T) {
	if _, ok := transport.AsCloseError(nil); ok {
		t.Error("nil error has no close")
	}
	if _, ok := transport.AsCloseError(errors.New("network")); ok {
		t.Error("a plain error has no close frame")
	}
	// A cause that knows its code wins, also when wrapped.
	ce, ok := transport.AsCloseError(errors.Join(errors.New("ctx"), coded{}))
	if !ok || ce.Code != transport.StatusPolicyViolation || ce.Reason != "why" {
		t.Errorf("coded cause = %+v %v", ce, ok)
	}
	// A close frame received from the peer.
	ce, ok = transport.AsCloseError(errors.Join(errors.New("read"), websocket.CloseError{Code: 1012, Reason: "restart"}))
	if !ok || ce.Code != transport.StatusServiceRestart || ce.Reason != "restart" {
		t.Errorf("close frame = %+v %v", ce, ok)
	}
}

// wsPair returns a client and server transport.WS over a real loopback socket.
func wsPair(t *testing.T, serverLimit, clientLimit int64) (client, server transport.WS) {
	t.Helper()
	serverCh := make(chan transport.WS, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"ocpp2.0.1"}})
		if err != nil {
			t.Errorf("Accept: %v", err)
			return
		}
		serverCh <- transport.NewCoderWSWithLimit(c, serverLimit)
		<-release
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	c, _, err := websocket.Dial(ctx, "ws"+srv.URL[len("http"):], &websocket.DialOptions{Subprotocols: []string{"ocpp2.0.1"}})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	client = transport.NewCoderWSWithLimit(c, clientLimit)
	t.Cleanup(func() { _ = client.(transport.Aborter).Abort() })
	select {
	case server = <-serverCh:
	case <-ctx.Done():
		t.Fatal("server side never accepted")
	}
	t.Cleanup(func() { _ = server.(transport.Aborter).Abort() })
	return client, server
}

func TestCoderWSSubprotocolPingAbort(t *testing.T) {
	client, server := wsPair(t, 0, 0)
	if client.Subprotocol() != "ocpp2.0.1" || server.Subprotocol() != "ocpp2.0.1" {
		t.Fatalf("subprotocols = %q / %q", client.Subprotocol(), server.Subprotocol())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// coder only delivers a pong while the pinging side is reading, and the
	// peer must read to answer: run a reader on each side.
	serverRead := make(chan error, 1)
	go func() { _, err := server.Read(ctx); serverRead <- err }()
	clientRead := make(chan error, 1)
	go func() { _, err := client.Read(ctx); clientRead <- err }()
	if err := client.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	// Abort drops the socket without a close handshake and unblocks the readers.
	if err := server.(transport.Aborter).Abort(); err != nil {
		t.Fatalf("Abort: %v", err)
	}
	if err := <-serverRead; err == nil {
		t.Fatal("server Read must fail once the socket is aborted")
	}
	if err := <-clientRead; err == nil {
		t.Fatal("client Read must observe the aborted socket")
	}
	if err := server.(transport.Aborter).Abort(); err != nil {
		t.Logf("second Abort: %v (allowed to report an error, must not panic)", err)
	}
}

func TestCoderWSReadLimit(t *testing.T) {
	big := strings.Repeat("x", 3<<20) // above the 1 MiB default
	small := strings.Repeat("y", 100)
	tests := []struct {
		name    string
		limit   int64
		payload string
		wantErr bool
	}{
		{"default limit accepts under 1 MiB", 0, small, false},
		{"default limit rejects over 1 MiB", 0, big, true},
		{"explicit limit rejects over it", 64, small, true},
		{"explicit limit accepts at or under it", 100, small, false},
		{"negative removes the limit", -1, big, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sender, receiver := wsPair(t, tc.limit, 0)
			// receiver is the server side with the limit under test; the
			// "client" returned first is the sender.
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			writeErr := make(chan error, 1)
			go func() { writeErr <- sender.Write(ctx, []byte(tc.payload)) }()
			got, err := receiver.Read(ctx)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("read %d bytes, want an error", len(got))
				}
				if !strings.Contains(err.Error(), "message too big") {
					t.Fatalf("err = %v, want a message-too-big error", err)
				}
				// RFC 6455 7.4.1: the peer is told with close code 1009.
				ce, ok := transport.AsCloseError(readErr(ctx, sender))
				if !ok || ce.Code != 1009 {
					t.Fatalf("sender saw %+v %v, want close status 1009", ce, ok)
				}
				return
			}
			if err != nil || string(got) != tc.payload {
				t.Fatalf("Read = %d bytes, %v", len(got), err)
			}
			if err := <-writeErr; err != nil {
				t.Fatalf("Write: %v", err)
			}
		})
	}
}

func readErr(ctx context.Context, ws transport.WS) error {
	_, err := ws.Read(ctx)
	return err
}

func TestFakeWSLifecycle(t *testing.T) {
	f := transport.NewFakeWS("ocpp1.6")
	if f.Subprotocol() != "ocpp1.6" {
		t.Fatalf("Subprotocol = %q", f.Subprotocol())
	}
	if _, _, ok := f.CloseCode(); ok {
		t.Fatal("CloseCode ok before Close")
	}
	ctx := context.Background()
	if err := f.Ping(ctx); err != nil || f.PingCount() != 1 {
		t.Fatalf("default Ping = %v count %d", err, f.PingCount())
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := f.Ping(cctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Ping with cancelled ctx = %v", err)
	}
	if _, err := f.Read(cctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Read with cancelled ctx = %v", err)
	}

	// The first Close wins; Abort after it keeps the first code.
	_ = f.Close(transport.StatusGoingAway, "first")
	_ = f.Close(transport.StatusNormalClosure, "second")
	_ = f.Abort()
	code, reason, ok := f.CloseCode()
	if !ok || code != transport.StatusGoingAway || reason != "first" {
		t.Fatalf("CloseCode = %d %q %v", code, reason, ok)
	}
	if err := f.Ping(ctx); !errors.Is(err, transport.ErrFakeClosed) {
		t.Errorf("Ping after Close = %v, want ErrFakeClosed", err)
	}
	if _, err := f.Read(ctx); !errors.Is(err, transport.ErrFakeClosed) {
		t.Errorf("Read after Close = %v", err)
	}
}

func TestFakeWSAbortRecordsAbnormalClosure(t *testing.T) {
	f := transport.NewFakeWS("ocpp1.6")
	var _ transport.Aborter = f
	if err := f.Abort(); err != nil {
		t.Fatal(err)
	}
	code, reason, ok := f.CloseCode()
	if !ok || code != transport.StatusAbnormalClosure || reason != "aborted" {
		t.Fatalf("CloseCode = %d %q %v", code, reason, ok)
	}
}

func TestFakeWSWriteHonoursContextWhenBufferFull(t *testing.T) {
	f := transport.NewFakeWS("ocpp1.6")
	ctx, cancel := context.WithCancel(context.Background())
	for i := 0; i < 64; i++ { // the sent buffer holds 64 messages
		if err := f.Write(ctx, []byte{byte(i)}); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	cancel()
	if err := f.Write(ctx, []byte("overflow")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Write on a full buffer with cancelled ctx = %v", err)
	}
	// Drain preserves order.
	for i := 0; i < 64; i++ {
		if got := <-f.Sent(); got[0] != byte(i) {
			t.Fatalf("message %d out of order: %v", i, got)
		}
	}
}

func TestFakeWSPingFuncResetAndError(t *testing.T) {
	f := transport.NewFakeWS("ocpp1.6")
	boom := errors.New("no pong")
	f.SetPingFunc(func(context.Context) error { return boom })
	if err := f.Ping(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("Ping = %v", err)
	}
	f.SetPingFunc(nil)
	if err := f.Ping(context.Background()); err != nil {
		t.Fatalf("Ping after reset = %v", err)
	}
	if f.PingCount() != 2 {
		t.Fatalf("PingCount = %d", f.PingCount())
	}
}
