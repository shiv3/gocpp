package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/cmd/gocpp-sim/sim"
	"github.com/shiv3/gocpp/cp"
	"github.com/shiv3/gocpp/csms"
	"github.com/shiv3/gocpp/internal/octrace"
	"github.com/shiv3/gocpp/internal/octrace/octracetest"
	v16msg "github.com/shiv3/gocpp/v16/messages"
	v16p "github.com/shiv3/gocpp/v16/profiles"
	"github.com/stretchr/testify/require"
)

// upstreamCSMS is the repo's own CSMS with a few handlers, behind a wrapper
// that remembers the Authorization header of each upgrade.
type upstreamCSMS struct {
	*httptest.Server
	mu   sync.Mutex
	auth []string
}

func (u *upstreamCSMS) authHeaders() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.auth...)
}

func newUpstream(t *testing.T) *upstreamCSMS {
	t.Helper()
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"))
	require.NoError(t, csms.On(srv, v16p.BootNotification, func(ctx context.Context, c *csms.Conn, req v16msg.BootNotificationRequest) (v16msg.BootNotificationResponse, error) {
		return v16msg.BootNotificationResponse{Status: v16msg.RegistrationStatusAccepted, CurrentTime: time.Now(), Interval: 300}, nil
	}))
	require.NoError(t, csms.On(srv, v16p.Authorize, func(ctx context.Context, c *csms.Conn, req v16msg.AuthorizeRequest) (v16msg.AuthorizeResponse, error) {
		parent := "GROUP-" + req.IDTag
		return v16msg.AuthorizeResponse{IDTagInfo: v16msg.IDTagInfo{Status: v16msg.IDTagInfoStatusAccepted, ParentIDTag: &parent}}, nil
	}))
	u := &upstreamCSMS{}
	h := srv.Handler()
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.auth = append(u.auth, r.Header.Get("Authorization"))
		u.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(u.Close)
	return u
}

func startProxy(t *testing.T, upstream string, rec recorder) string {
	t.Helper()
	uu, err := url.Parse("ws" + strings.TrimPrefix(upstream, "http"))
	require.NoError(t, err)
	client, err := newClient(false, "")
	require.NoError(t, err)
	p := &proxy{upstream: uu, client: client, rec: rec, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ts := httptest.NewServer(p.Handler())
	t.Cleanup(func() { ts.Close(); p.active.Wait() })
	return "ws" + strings.TrimPrefix(ts.URL, "http")
}

func readLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	s := octracetest.Schema(t)
	var out []map[string]any
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		out = append(out, octracetest.ValidateLine(t, s, sc.Bytes()))
	}
	require.NoError(t, sc.Err())
	return out
}

func writeScenario(t *testing.T, proxyURL string) sim.Scenario {
	t.Helper()
	sc, err := sim.ParseScenario([]byte(`
version: "1.6"
cpId: CP_PROXIED
csmsUrl: "` + proxyURL + `/ocpp/"
steps:
  - action: BootNotification
    payload: {chargePointVendor: Acme, chargePointModel: M1}
  - action: Authorize
    payload: {idTag: RFID-SECRET}
  - action: Heartbeat
    payload: {}
`))
	require.NoError(t, err)
	return sc
}

func TestProxyRecordsBothDirectionsInOrder(t *testing.T) {
	up := newUpstream(t)
	out := filepath.Join(t.TempDir(), "trace.jsonl")
	rec, err := newFileRecorder(out, "")
	require.NoError(t, err)
	proxyURL := startProxy(t, up.URL, rec)

	results, err := sim.Run(t.Context(), writeScenario(t, proxyURL))
	require.NoError(t, err)
	require.Len(t, results, 3)
	require.NoError(t, results[0].Err)
	require.Contains(t, string(results[1].Response), "GROUP-RFID-SECRET", "the station got the CSMS's real answer")
	require.Error(t, results[2].Err, "Heartbeat has no handler upstream: CALLERROR relayed")
	time.Sleep(100 * time.Millisecond)
	require.NoError(t, rec.Close())

	recs := readLines(t, out)
	type want struct{ dir, typ, action string }
	var got []want
	for _, r := range recs {
		a, _ := r["action"].(string)
		got = append(got, want{r["direction"].(string), r["messageType"].(string), a})
		require.Equal(t, "1.1", r["schemaVersion"])
		require.Equal(t, "json", r["transport"])
		require.Equal(t, "CP_PROXIED", r["chargePointId"])
		require.Equal(t, "1.6", r["ocppVersion"])
		require.NotEmpty(t, r["raw"])
	}
	require.Equal(t, []want{
		{"cp-to-csms", "CALL", "BootNotification"},
		{"csms-to-cp", "CALLRESULT", "BootNotification"}, // action back-filled
		{"cp-to-csms", "CALL", "Authorize"},
		{"csms-to-cp", "CALLRESULT", "Authorize"},
		{"cp-to-csms", "CALL", "Heartbeat"},
		{"csms-to-cp", "CALLERROR", "Heartbeat"},
	}, got)
	// A call and its answer share the message id; raw is the frame as relayed.
	require.Equal(t, recs[0]["messageId"], recs[1]["messageId"])
	require.Contains(t, recs[3]["raw"], `"parentIdTag":"GROUP-RFID-SECRET"`)
	require.Contains(t, recs[5], "error")
	// Not redacted unless asked.
	require.Equal(t, "RFID-SECRET", recs[2]["payload"].(map[string]any)["idTag"])
}

func TestProxyRedactsIDTagsConsistentlyAndNeverRecordsCredentials(t *testing.T) {
	up := newUpstream(t)
	out := filepath.Join(t.TempDir(), "trace.jsonl")
	rec, err := newFileRecorder(out, "", octrace.WithRedactor(octrace.NewRedactor()))
	require.NoError(t, err)
	proxyURL := startProxy(t, up.URL, rec)

	c := cp.NewClient("CP_AUTH", proxyURL+"/ocpp/CP_AUTH", cp.WithSubProtocols("ocpp1.6"), cp.WithBasicAuth("CP_AUTH", "hunter2-password"))
	require.NoError(t, c.Connect(t.Context()))
	for i := 0; i < 2; i++ {
		resp, err := cp.CallRaw(t.Context(), c, "Authorize", []byte(`{"idTag":"RFID-SECRET"}`))
		require.NoError(t, err)
		// The station still talks to the real CSMS with the real token.
		require.Contains(t, string(resp), "GROUP-RFID-SECRET")
	}
	_, err = cp.CallRaw(t.Context(), c, "Authorize", []byte(`{"idTag":"OTHER-TAG"}`))
	require.NoError(t, err)
	c.Close()
	time.Sleep(100 * time.Millisecond)
	require.NoError(t, rec.Close())

	// Basic auth reached the upstream untouched ...
	var basic bool
	for _, h := range up.authHeaders() {
		basic = basic || strings.HasPrefix(h, "Basic ")
	}
	require.True(t, basic, "Authorization is forwarded upstream: %v", up.authHeaders())

	// ... but is nowhere in the trace, and neither are the real tokens.
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	for _, secret := range []string{"RFID-SECRET", "OTHER-TAG", "hunter2", "Basic ", "Authorization", "Q1BfQVVUSDpodW50ZXIy"} {
		require.NotContains(t, string(data), secret)
	}
	recs := readLines(t, out)
	require.Len(t, recs, 6)
	tag := func(i int) string { return recs[i]["payload"].(map[string]any)["idTag"].(string) }
	require.Equal(t, tag(0), tag(2), "same token, same pseudonym")
	require.NotEqual(t, tag(0), tag(4))
	require.Contains(t, recs[1]["raw"], `"parentIdTag":"`+"TOKEN-")
	require.Equal(t, true, recs[0]["meta"].(map[string]any)["redacted"])
}

func TestProxyTraceDirWritesOneFilePerStation(t *testing.T) {
	up := newUpstream(t)
	dir := t.TempDir()
	rec, err := newFileRecorder("", dir)
	require.NoError(t, err)
	proxyURL := startProxy(t, up.URL, rec)
	for _, id := range []string{"A1", "B2"} {
		c := cp.NewClient(id, proxyURL+"/ocpp/"+id, cp.WithSubProtocols("ocpp1.6"))
		require.NoError(t, c.Connect(t.Context()))
		_, err := cp.CallRaw(t.Context(), c, "BootNotification", []byte(`{"chargePointVendor":"V","chargePointModel":"M"}`))
		require.NoError(t, err)
		c.Close()
	}
	time.Sleep(100 * time.Millisecond)
	require.NoError(t, rec.Close())
	for _, id := range []string{"A1", "B2"} {
		recs := readLines(t, filepath.Join(dir, id+".jsonl"))
		require.Len(t, recs, 2)
		require.Equal(t, id, recs[0]["chargePointId"])
	}
}

func TestProxyRecordsOddFramesAndMirrorsClose(t *testing.T) {
	// A raw WebSocket "CSMS" that echoes whatever it receives, then closes 4001.
	gotSub := make(chan string, 1)
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"ocpp2.0.1"}})
		if err != nil {
			return
		}
		gotSub <- c.Subprotocol()
		for i := 0; i < 2; i++ {
			typ, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			_ = c.Write(r.Context(), typ, data)
		}
		_ = c.Close(4001, "bye")
	}))
	defer echo.Close()

	out := filepath.Join(t.TempDir(), "trace.jsonl")
	rec, err := newFileRecorder(out, "")
	require.NoError(t, err)
	proxyURL := startProxy(t, echo.URL, rec)

	// The station offers two subprotocols; the upstream picks ocpp2.0.1 and the
	// proxy must hand exactly that back.
	c, resp, err := websocket.Dial(t.Context(), proxyURL+"/x/ST", &websocket.DialOptions{Subprotocols: []string{"ocpp1.6", "ocpp2.0.1"}})
	require.NoError(t, err)
	require.Equal(t, "ocpp2.0.1", c.Subprotocol())
	require.Equal(t, "ocpp2.0.1", resp.Header.Get("Sec-WebSocket-Protocol"))
	require.Equal(t, "ocpp2.0.1", <-gotSub)

	require.NoError(t, c.Write(t.Context(), websocket.MessageText, []byte("this is not OCPP")))
	_, d, err := c.Read(t.Context())
	require.NoError(t, err)
	require.Equal(t, "this is not OCPP", string(d), "text relayed unchanged both ways")
	require.NoError(t, c.Write(t.Context(), websocket.MessageBinary, []byte{0xde, 0xad}))
	typ, d, err := c.Read(t.Context())
	require.NoError(t, err)
	require.Equal(t, websocket.MessageBinary, typ)
	require.Equal(t, []byte{0xde, 0xad}, d)

	_, _, err = c.Read(t.Context())
	var ce websocket.CloseError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, websocket.StatusCode(4001), ce.Code, "the upstream's close code reaches the station")
	require.Equal(t, "bye", ce.Reason)
	time.Sleep(100 * time.Millisecond)
	require.NoError(t, rec.Close())

	recs := readLinesNoSchema(t, out)
	require.Len(t, recs, 4, "malformed and binary frames are recorded too")
	require.Equal(t, "this is not OCPP", recs[0]["raw"])
	require.Equal(t, "cp-to-csms", recs[0]["direction"])
	require.Equal(t, "csms-to-cp", recs[1]["direction"])
	require.NotEmpty(t, recs[0]["meta"].(map[string]any)["malformed"])
	require.Equal(t, true, recs[2]["meta"].(map[string]any)["binary"])
	require.Equal(t, "2.0.1", recs[0]["ocppVersion"])
}

func TestProxyPassesUpstreamRefusalThrough(t *testing.T) {
	deny := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="ocpp"`)
		http.Error(w, "no", http.StatusUnauthorized)
	}))
	defer deny.Close()
	rec, err := newFileRecorder(filepath.Join(t.TempDir(), "t.jsonl"), "")
	require.NoError(t, err)
	defer func() { _ = rec.Close() }()
	proxyURL := startProxy(t, deny.URL, rec)
	_, resp, err := websocket.Dial(t.Context(), proxyURL+"/ocpp/CP1", &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.Error(t, err)
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	require.Equal(t, `Basic realm="ocpp"`, resp.Header.Get("WWW-Authenticate"))
}

func TestProxyUpstreamTLSIsVerifiedByDefault(t *testing.T) {
	tlsUp := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer tlsUp.Close()
	rec, err := newFileRecorder(filepath.Join(t.TempDir(), "t.jsonl"), "")
	require.NoError(t, err)
	defer func() { _ = rec.Close() }()
	proxyURL := startProxy(t, tlsUp.URL, rec) // httptest's certificate is not trusted
	_, resp, err := websocket.Dial(t.Context(), proxyURL+"/ocpp/CP1", nil)
	require.Error(t, err)
	require.Equal(t, http.StatusBadGateway, resp.StatusCode)
}

func TestRunValidatesFlags(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"--upstream", "http://x"},
		{"--upstream", "ws://x"},
		{"--upstream", "ws://x", "--trace-output", "a", "--trace-dir", "b"},
	} {
		require.Error(t, run(t.Context(), args, io.Discard, nil), args)
	}
}

func TestRunServesUntilCancelled(t *testing.T) {
	up := newUpstream(t)
	out := filepath.Join(t.TempDir(), "t.jsonl")
	ctx, cancel := context.WithCancel(t.Context())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"--listen", "127.0.0.1:0", "--upstream", "ws" + strings.TrimPrefix(up.URL, "http"), "--trace-output", out, "--redact-idtags"}, io.Discard, ready)
	}()
	addr := <-ready
	c := cp.NewClient("CPR", "ws://"+addr+"/ocpp/CPR", cp.WithSubProtocols("ocpp1.6"))
	require.NoError(t, c.Connect(ctx))
	_, err := cp.CallRaw(ctx, c, "Authorize", []byte(`{"idTag":"SECRET"}`))
	require.NoError(t, err)
	cancel() // the station is still connected: shutdown must not hang
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("run did not return")
	}
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	require.NotContains(t, string(data), "SECRET")
	require.Equal(t, 2, bytes.Count(data, []byte("\n")))
}

func readLinesNoSchema(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var out []map[string]any
	for _, l := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var m map[string]any
		require.NoError(t, json.Unmarshal(l, &m))
		out = append(out, m)
	}
	return out
}

func TestProxyRelaysPingsToTheOtherLeg(t *testing.T) {
	pinged := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			OnPingReceived: func(context.Context, []byte) bool { pinged <- struct{}{}; return true },
		})
		if err != nil {
			return
		}
		_, _, _ = c.Read(r.Context()) // keeps the read loop (and ping handling) running
	}))
	defer srv.Close()
	rec, err := newFileRecorder(filepath.Join(t.TempDir(), "t.jsonl"), "")
	require.NoError(t, err)
	defer func() { _ = rec.Close() }()
	proxyURL := startProxy(t, srv.URL, rec)

	c, _, err := websocket.Dial(t.Context(), proxyURL+"/ocpp/CP1", nil)
	require.NoError(t, err)
	defer func() { _ = c.CloseNow() }()
	ctx := c.CloseRead(t.Context()) // runs the reader that handles the pong
	require.NoError(t, c.Ping(ctx))
	select {
	case <-pinged:
	case <-time.After(5 * time.Second):
		t.Fatal("the station's ping never reached the upstream")
	}
}
