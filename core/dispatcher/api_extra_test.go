package dispatcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/observability"
	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/core/schema"
	"github.com/shiv3/gocpp/core/transport"
	"github.com/stretchr/testify/require"
)

// OCPP 1.6J section 4.2.3 and OCPP 2.0.1 Part 4 section 4.2.3 define the error
// codes; SchemaErrorCode's doc comment maps JSON-Schema keywords onto them.
func TestSchemaErrorCode(t *testing.T) {
	viol := func(kw string, atRoot bool) error {
		return fmt.Errorf("wrapped: %w", &schema.ViolationError{Keyword: kw, AtRoot: atRoot})
	}
	tests := []struct {
		name string
		err  error
		want ocppj.ErrorCode
	}{
		{"required", viol("required", true), ocppj.ErrorCodeOccurrenceConstraintViolation},
		{"minItems", viol("minItems", false), ocppj.ErrorCodeOccurrenceConstraintViolation},
		{"maxItems", viol("maxItems", false), ocppj.ErrorCodeOccurrenceConstraintViolation},
		{"minProperties", viol("minProperties", true), ocppj.ErrorCodeOccurrenceConstraintViolation},
		{"maxProperties", viol("maxProperties", true), ocppj.ErrorCodeOccurrenceConstraintViolation},
		{"enum", viol("enum", false), ocppj.ErrorCodePropertyConstraintViolation},
		{"const", viol("const", false), ocppj.ErrorCodePropertyConstraintViolation},
		{"maxLength", viol("maxLength", false), ocppj.ErrorCodePropertyConstraintViolation},
		{"minLength", viol("minLength", false), ocppj.ErrorCodePropertyConstraintViolation},
		{"minimum", viol("minimum", false), ocppj.ErrorCodePropertyConstraintViolation},
		{"exclusiveMaximum", viol("exclusiveMaximum", false), ocppj.ErrorCodePropertyConstraintViolation},
		{"multipleOf", viol("multipleOf", false), ocppj.ErrorCodePropertyConstraintViolation},
		{"pattern", viol("pattern", false), ocppj.ErrorCodePropertyConstraintViolation},
		{"format", viol("format", false), ocppj.ErrorCodePropertyConstraintViolation},
		{"type below the root", viol("type", false), ocppj.ErrorCodeTypeConstraintViolation},
		{"type at the root (not an object)", viol("type", true), ocppj.ErrorCodeFormationViolation},
		{"additionalProperties", viol("additionalProperties", true), ocppj.ErrorCodeFormationViolation},
		{"unknown keyword", viol("oneOf", false), ocppj.ErrorCodeFormationViolation},
		{"empty keyword", viol("", false), ocppj.ErrorCodeFormationViolation},
		{"not a violation (undecodable JSON)", errors.New("decode instance: eof"), ocppj.ErrorCodeFormationViolation},
		{"nil error", nil, ocppj.ErrorCodeFormationViolation},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, SchemaErrorCode(tc.err))
		})
	}
}

func TestDecodeErrorCode(t *testing.T) {
	type req struct {
		N int `json:"n"`
	}
	var typed req
	typeErr := json.Unmarshal([]byte(`{"n":"x"}`), &typed)
	var rootTypeErr error = json.Unmarshal([]byte(`[1]`), &typed)
	syntaxErr := json.Unmarshal([]byte(`{`), &typed)
	require.Error(t, typeErr)
	require.Error(t, rootTypeErr)

	require.Equal(t, ocppj.ErrorCodeTypeConstraintViolation, DecodeErrorCode(typeErr), "a property of the wrong JSON type")
	require.Equal(t, ocppj.ErrorCodeTypeConstraintViolation, DecodeErrorCode(fmt.Errorf("w: %w", typeErr)))
	require.Equal(t, ocppj.ErrorCodeFormationViolation, DecodeErrorCode(rootTypeErr), "the payload itself being the wrong type is structural")
	require.Equal(t, ocppj.ErrorCodeFormationViolation, DecodeErrorCode(syntaxErr))
	require.Equal(t, ocppj.ErrorCodeFormationViolation, DecodeErrorCode(errors.New("other")))

	ce := NewDecodeError(typeErr)
	require.Equal(t, ocppj.ErrorCodeTypeConstraintViolation, ce.Code)
	var de *decodeError
	require.ErrorAs(t, ce, &de, "the CALLERROR keeps the decode marker so ErrorCodeMapper can tell it from an application error")
	require.ErrorIs(t, ce, typeErr)
}

func TestMapHandlerError(t *testing.T) {
	own := ocppj.NewCallError(ocppj.ErrorCodeSecurityError, "no", nil)
	tests := []struct {
		name string
		err  error
		code ocppj.ErrorCode
		same bool
	}{
		{"a CallError is passed through", own, ocppj.ErrorCodeSecurityError, true},
		{"a wrapped CallError is passed through", fmt.Errorf("w: %w", own), ocppj.ErrorCodeSecurityError, true},
		{"unknown action", ocppj.ErrUnknownAction, ocppj.ErrorCodeNotImplemented, false},
		{"wrong direction", ocppj.ErrInvalidDirection, ocppj.ErrorCodeMessageTypeNotSupported, false},
		{"context cancelled", context.Canceled, ocppj.ErrorCodeInternalError, false},
		{"deadline exceeded", fmt.Errorf("db: %w", context.DeadlineExceeded), ocppj.ErrorCodeInternalError, false},
		{"anything else is an internal error", errors.New("boom"), ocppj.ErrorCodeInternalError, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := mapHandlerError(tc.err)
			require.Equal(t, tc.code, got.Code)
			if tc.same {
				require.Same(t, own, got)
			}
		})
	}
	require.Equal(t, "request cancelled", mapHandlerError(context.Canceled).Description, "internal detail of a cancellation is not leaked")
}

func TestMustJSON(t *testing.T) {
	require.JSONEq(t, `{"a":1}`, string(mustJSON(map[string]int{"a": 1})))
	require.Equal(t, "{}", string(mustJSON(make(chan int))), "an unmarshalable value degrades to an empty object")
}

func TestRegistryVersionedHandlersTakePrecedence(t *testing.T) {
	r := NewHandlerRegistry()
	mk := func(tag string) HandlerFunc {
		return func(context.Context, *Conn, []byte) ([]byte, error) { return []byte(tag), nil }
	}
	call := func(h HandlerFunc) string { out, _ := h(context.Background(), nil, nil); return string(out) }
	r.Register("Reset", mk("generic"))
	r.RegisterVersion(ocppj.V201, "Reset", mk("v201"))

	h, ok := r.ResolveFor(ocppj.V201, "Reset")
	require.True(t, ok)
	require.Equal(t, "v201", call(h))
	h, ok = r.ResolveFor(ocppj.V16, "Reset")
	require.True(t, ok)
	require.Equal(t, "generic", call(h), "other versions keep the version-agnostic handler")
	_, ok = r.ResolveFor(ocppj.V16, "Nope")
	require.False(t, ok)

	r.SetFallback(func(_ context.Context, _ *Conn, action string, _ []byte) ([]byte, error) {
		return []byte("fallback:" + action), nil
	})
	h, ok = r.ResolveFor(ocppj.V16, "Nope")
	require.True(t, ok)
	require.Equal(t, "fallback:Nope", call(h), "the catch-all is last in the order")

	sendTag := ""
	sh := func(tag string) SendHandlerFunc {
		return func(context.Context, *Conn, []byte) error { sendTag = tag; return nil }
	}
	r.RegisterSend("Notify", sh("generic"))
	r.RegisterSendVersion(ocppj.V21, "Notify", sh("v21"))
	s, ok := r.ResolveSendFor(ocppj.V21, "Notify")
	require.True(t, ok)
	_ = s(context.Background(), nil, nil)
	require.Equal(t, "v21", sendTag)
	s, ok = r.ResolveSendFor(ocppj.V201, "Notify")
	require.True(t, ok)
	_ = s(context.Background(), nil, nil)
	require.Equal(t, "generic", sendTag)
	_, ok = r.LookupSend("Notify")
	require.True(t, ok)
	_, ok = r.LookupSend("Missing")
	require.False(t, ok)
}

type boundedRec struct {
	observability.NoOp
	mu    sync.Mutex
	calls []string
}

func (r *boundedRec) rec(s string) { r.mu.Lock(); r.calls = append(r.calls, s); r.mu.Unlock() }
func (r *boundedRec) CallStarted(v, a, d string) {
	r.rec(fmt.Sprintf("start %s %s %s", v, a, d))
}
func (r *boundedRec) CallCompleted(v, a, d string, _ time.Duration, st string) {
	r.rec(fmt.Sprintf("done %s %s %s %s", v, a, d, st))
}
func (r *boundedRec) SchemaValidationFailure(v, a, d string) {
	r.rec(fmt.Sprintf("schema %s %s %s", v, a, d))
}

func TestMetricsHookBoundedLimitsInboundActionCardinality(t *testing.T) {
	rec := &boundedRec{}
	known := func(a string) bool { return a == "Heartbeat" }
	h := MetricsHookBounded(rec, "1.6", known)
	h.CallStarted("Heartbeat", "inbound")
	h.CallStarted("Invented42", "inbound")
	h.CallStarted("Invented42", "outbound") // the server chose it: not bounded
	h.CallCompleted("Invented43", "inbound", time.Second, "ok")
	h.(schemaValidationMetricsHook).SchemaValidationFailure("1.6", "Invented44", "inbound")
	require.Equal(t, []string{
		"start 1.6 Heartbeat inbound",
		"start 1.6 other inbound",
		"start 1.6 Invented42 outbound",
		"done 1.6 other inbound ok",
		"schema 1.6 other inbound",
	}, rec.calls)

	// Without a bound every action passes unchanged.
	rec2 := &boundedRec{}
	MetricsHookFrom(rec2, "2.0.1").CallStarted("Whatever", "inbound")
	require.Equal(t, []string{"start 2.0.1 Whatever inbound"}, rec2.calls)
}

type extMetrics struct {
	observability.NoOp
	got []string
}

func (e *extMetrics) ConnectionCount(v string, d int) {
	e.got = append(e.got, fmt.Sprintf("conn %s %d", v, d))
}
func (e *extMetrics) PendingCallCount(v string, d int) {
	e.got = append(e.got, fmt.Sprintf("pending %s %d", v, d))
}
func (e *extMetrics) OutboundQueueDepth(v string, d int) {
	e.got = append(e.got, fmt.Sprintf("qd %s %d", v, d))
}
func (e *extMetrics) PingLatency(v string, d time.Duration) {
	e.got = append(e.got, fmt.Sprintf("ping %s %v", v, d))
}
func (e *extMetrics) BadFrame(v, r string)           { e.got = append(e.got, "bad "+v+" "+r) }
func (e *extMetrics) InboundRateLimited(v, o string) { e.got = append(e.got, "rl "+v+" "+o) }
func (e *extMetrics) SchemaSoftViolation(v, a, k, kw string) {
	e.got = append(e.got, fmt.Sprintf("soft %s %s %s %s", v, a, k, kw))
}

func TestMetricsBridgeForwardsOptionalExtensionsOnlyWhenImplemented(t *testing.T) {
	e := &extMetrics{}
	b := MetricsHookFrom(e, "1.6").(*metricsBridge)
	b.ConnectionOpened()
	b.ConnectionClosed()
	b.PendingDelta(2)
	b.OutboundQueueDepth("1.6", 3)
	b.PingLatency("1.6", time.Millisecond)
	b.BadFrame("1.6", "parse")
	b.InboundRateLimited("1.6", "rejected")
	b.SchemaSoftViolation("1.6", "Reset", "type", "enum")
	require.Equal(t, []string{
		"conn 1.6 1", "conn 1.6 -1", "pending 1.6 2", "qd 1.6 3", "ping 1.6 1ms", "bad 1.6 parse", "rl 1.6 rejected",
		"soft 1.6 Reset type enum",
	}, e.got)

	// A plain Metrics (no extensions) is simply not told: no panic.
	plain := MetricsHookFrom(observability.NoOp{}, "1.6").(*metricsBridge)
	plain.OutboundQueueDepth("1.6", 1)
	plain.PingLatency("1.6", 1)
	plain.BadFrame("1.6", "x")
	plain.InboundRateLimited("1.6", "x")
	plain.SchemaSoftViolation("1.6", "a", "b", "c")
}

func startedConn(t *testing.T, sub string, mutate func(*Config), reg *HandlerRegistry, meta ...ConnMetadata) (*Conn, *transport.FakeWS) {
	t.Helper()
	f := transport.NewFakeWS(sub)
	cfg := DefaultConfig()
	if mutate != nil {
		mutate(&cfg)
	}
	if reg == nil {
		reg = NewHandlerRegistry()
	}
	c := NewConn("CP_1", f, cfg, reg, meta...)
	c.Start(context.Background())
	t.Cleanup(func() { _ = c.Close(nil) })
	return c, f
}

func TestConnAccessors(t *testing.T) {
	owner := &struct{ n int }{1}
	tests := []struct {
		name     string
		meta     ConnMetadata
		wantIP   string
		wantAddr string
	}{
		{"explicit client ip wins", ConnMetadata{RemoteAddr: "10.0.0.1:5555", ClientIP: "203.0.113.9"}, "203.0.113.9", "10.0.0.1:5555"},
		{"host of remote addr", ConnMetadata{RemoteAddr: "10.0.0.1:5555"}, "10.0.0.1", "10.0.0.1:5555"},
		{"ipv6 host", ConnMetadata{RemoteAddr: "[2001:db8::1]:443"}, "2001:db8::1", "[2001:db8::1]:443"},
		{"remote addr without a port is returned as is", ConnMetadata{RemoteAddr: "pipe"}, "pipe", "pipe"},
		{"nothing known", ConnMetadata{}, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.meta.Owner = owner
			c, _ := startedConn(t, "ocpp2.0.1", nil, nil, tc.meta)
			require.Equal(t, tc.wantIP, c.ClientIP())
			require.Equal(t, tc.wantAddr, c.RemoteAddr())
			require.Same(t, owner, c.Owner())
			require.Equal(t, "CP_1", c.ID())
			require.Equal(t, "ocpp2.0.1", c.Subprotocol())
			require.Equal(t, ocppj.V201, c.Version())
		})
	}
	c, _ := startedConn(t, "ocpp1.6", nil, nil)
	require.Nil(t, c.Owner())
	require.Equal(t, ocppj.V16, c.Version())
}

func TestConnAttachmentSetUpdateGet(t *testing.T) {
	c, _ := startedConn(t, "ocpp1.6", nil, nil)
	require.Nil(t, c.Attachment())
	c.SetAttachment(1)
	require.Equal(t, 1, c.Attachment())
	c.UpdateAttachment(func(old any) any { return old.(int) + 41 })
	require.Equal(t, 42, c.Attachment())

	// Concurrent read-modify-write updates must not lose increments.
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.UpdateAttachment(func(old any) any { return old.(int) + 1 })
		}()
	}
	wg.Wait()
	require.Equal(t, 92, c.Attachment())
}

func TestConnQuiesceUnquiesce(t *testing.T) {
	c, _ := startedConn(t, "ocpp1.6", nil, nil)
	require.False(t, c.Draining())
	c.Quiesce()
	require.True(t, c.Draining())
	require.False(t, c.beginCall(), "a quiesced connection refuses new outbound calls")
	c.Unquiesce()
	require.False(t, c.Draining())
	require.True(t, c.beginCall())
	c.endCall()

	// After the connection is closed Unquiesce has no effect.
	c.Quiesce()
	require.NoError(t, c.Close(nil))
	c.Unquiesce()
	require.True(t, c.Draining())
}

func TestAfterReplyRunsAfterTheCallResultInOrderAndNeverAfterAnError(t *testing.T) {
	var (
		mu     sync.Mutex
		events []string
	)
	note := func(s string) { mu.Lock(); events = append(events, s); mu.Unlock() }
	ran := make(chan struct{}, 4)
	var fake *transport.FakeWS
	var onWireAtFirst atomic.Int64

	reg := NewHandlerRegistry()
	reg.Register("Heartbeat", func(ctx context.Context, _ *Conn, _ []byte) ([]byte, error) {
		require.True(t, AfterReply(ctx, func(context.Context) {
			onWireAtFirst.Store(int64(len(fake.Sent()))) // the CALLRESULT is already queued on the socket
			note("first")
			ran <- struct{}{}
		}))
		require.True(t, AfterReply(ctx, func(context.Context) { note("second"); ran <- struct{}{} }))
		require.True(t, AfterReply(ctx, func(context.Context) { defer func() { ran <- struct{}{} }(); panic("callback panic") }))
		require.False(t, AfterReply(ctx, nil), "a nil callback is refused")
		return []byte(`{}`), nil
	})
	reg.Register("Reset", func(ctx context.Context, _ *Conn, _ []byte) ([]byte, error) {
		AfterReply(ctx, func(context.Context) { note("must-not-run") })
		return nil, errors.New("handler failed")
	})
	_, f := startedConn(t, "ocpp1.6", nil, reg)
	fake = f

	f.Inject([]byte(`[2,"1","Heartbeat",{}]`))
	for i := 0; i < 3; i++ {
		<-ran
	}
	require.EqualValues(t, 1, onWireAtFirst.Load(), "callbacks start only after the CALLRESULT was written")
	require.JSONEq(t, `[3,"1",{}]`, string(<-f.Sent()))
	mu.Lock()
	require.Equal(t, []string{"first", "second"}, events, "callbacks run in registration order")
	mu.Unlock()

	f.Inject([]byte(`[2,"2","Reset",{}]`))
	var errFrame []any
	require.NoError(t, json.Unmarshal(<-f.Sent(), &errFrame))
	require.EqualValues(t, 4, errFrame[0], "a failing handler is answered with a CALLERROR")
	// A follow-up round trip proves the connection processed everything.
	f.Inject([]byte(`[2,"3","Heartbeat",{}]`))
	<-f.Sent()
	for i := 0; i < 3; i++ {
		<-ran
	}
	mu.Lock()
	defer mu.Unlock()
	require.NotContains(t, events, "must-not-run")
}

func TestAfterReplyRefusedOutsideAHandlerAndAfterTheReply(t *testing.T) {
	require.False(t, AfterReply(context.Background(), func(context.Context) {}))

	stash := make(chan context.Context, 1)
	reg := NewHandlerRegistry()
	reg.Register("Heartbeat", func(ctx context.Context, _ *Conn, _ []byte) ([]byte, error) {
		stash <- ctx
		return []byte(`{}`), nil
	})
	_, f := startedConn(t, "ocpp1.6", nil, reg)
	f.Inject([]byte(`[2,"1","Heartbeat",{}]`))
	<-f.Sent()
	require.False(t, AfterReply(<-stash, func(context.Context) { t.Error("must not run") }), "the reply was already sent")
}
