package cp

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/dispatcher"
	"github.com/shiv3/gocpp/core/observability"
	"github.com/shiv3/gocpp/core/schema"
	"github.com/shiv3/gocpp/core/transport"
	"github.com/stretchr/testify/require"
)

func apply(opts ...Option) *clientConfig {
	cfg := defaultClientConfig()
	for _, o := range opts {
		o.apply(&cfg)
	}
	return &cfg
}

func TestOptionsSetTheDocumentedFields(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	obs := observability.FrameObserver(func(context.Context, observability.FrameEvent) {})
	pool := dispatcher.NewHandlerPool(1)
	t.Cleanup(pool.Close)
	mapper := func(dispatcher.ErrorContext) (string, bool) { return "X", true }
	loc := time.FixedZone("JST", 9*3600)
	enc := schema.TimeEncoding{UTC: true}

	cfg := apply(
		WithCompression(transport.CompressionDisabled),
		WithHandlerPool(pool),
		WithLogger(logger),
		WithCallTimeout(7*time.Second),
		WithWebSocketReadTimeout(11*time.Second),
		WithMaxBadFrames(3, time.Minute),
		WithInboundRateLimit(5, 2),
		WithInboundRateLimitAction(dispatcher.RateLimitClose),
		WithValidateErrorCodes(),
		WithAsyncQueueSize(9),
		WithOutboundValidation(false),
		WithFrameObserver(obs),
		WithAnswerInvalidResponses(true),
		WithLenientTimeLocation(loc),
		WithTimeEncoding(enc),
		WithErrorCodeMapper(mapper),
		WithMessageIDPolicy(dispatcher.MessageIDReject),
	)
	d := cfg.dispatcher
	require.Equal(t, transport.CompressionDisabled, cfg.compressionMode)
	require.Same(t, pool, d.HandlerPool)
	require.Same(t, logger, d.Logger)
	require.Equal(t, 7*time.Second, d.CallTimeout)
	require.Equal(t, 11*time.Second, d.ReadTimeout)
	require.Equal(t, 3, d.MaxBadFrames)
	require.Equal(t, time.Minute, d.BadFrameWindow)
	require.Equal(t, 5.0, d.InboundRate)
	require.Equal(t, 2, d.InboundBurst)
	require.Equal(t, dispatcher.RateLimitClose, d.InboundRateAction)
	require.True(t, d.ValidateErrorCodes)
	require.Equal(t, 9, d.AsyncQueueSize)
	require.True(t, d.SkipOutboundValidation, "WithOutboundValidation(false) skips validation of outbound payloads")
	require.NotNil(t, d.FrameObserver)
	require.True(t, d.AnswerInvalidResponse)
	require.Same(t, loc, cfg.lenientTimeLocation)
	require.Equal(t, enc, cfg.timeEncoding)
	require.NotNil(t, d.ErrorCodeMapper)
	require.Equal(t, dispatcher.MessageIDReject, d.MessageIDPolicy)

	require.False(t, apply(WithOutboundValidation(true)).dispatcher.SkipOutboundValidation)
	require.False(t, apply(WithAnswerInvalidResponses(true), WithAnswerInvalidResponses(false)).dispatcher.AnswerInvalidResponse, "false turns it off again")
}

func TestOfflineQueueOptionSerializesCalls(t *testing.T) {
	cfg := apply(WithConcurrentCalls(), WithOfflineQueue(8))
	require.Equal(t, 8, cfg.offlineQueueCapacity)
	require.True(t, cfg.dispatcher.SerializeOutboundCalls, "the offline queue relies on one outstanding CALL")

	cfg = apply(WithOfflineQueue(8), WithOfflineQueue(0))
	require.Zero(t, cfg.offlineQueueCapacity, "capacity <= 0 disables the queue")
	cfg = apply(WithOfflineQueue(8), WithOfflineQueue(-1))
	require.Zero(t, cfg.offlineQueueCapacity)

	require.True(t, defaultClientConfig().dispatcher.SerializeOutboundCalls, "serialized calls are the default (OCPP-J 4.1.1)")
	require.False(t, apply(WithConcurrentCalls()).dispatcher.SerializeOutboundCalls)
	require.True(t, apply(WithConcurrentCalls(), WithSerializedCalls()).dispatcher.SerializeOutboundCalls)
}

func TestSizeOptionsIgnoreNonPositiveValues(t *testing.T) {
	def := defaultClientConfig().dispatcher
	require.Equal(t, def.MaxMessageSize, apply(WithMaxMessageSize(0)).dispatcher.MaxMessageSize)
	require.Equal(t, def.MaxMessageSize, apply(WithMaxMessageSize(-5)).dispatcher.MaxMessageSize)
	require.EqualValues(t, 4096, apply(WithMaxMessageSize(4096)).dispatcher.MaxMessageSize)
	require.EqualValues(t, -1, apply(WithUnlimitedMessageSize()).dispatcher.MaxMessageSize)
	require.EqualValues(t, 4096, apply(WithUnlimitedMessageSize(), WithMaxMessageSize(4096)).dispatcher.MaxMessageSize, "a later limit puts the cap back")

	require.Equal(t, def.InboundQueueSize, apply(WithInboundQueueSize(0)).dispatcher.InboundQueueSize)
	require.Equal(t, 32, apply(WithInboundQueueSize(32)).dispatcher.InboundQueueSize)
}

func TestSchemaModeLastOptionWinsAcrossLenientAndOCPPGo(t *testing.T) {
	cfg := apply(WithOCPPGoValidation())
	require.Equal(t, dispatcher.SchemaModeLenient, cfg.dispatcher.SchemaMode)
	require.True(t, cfg.ocppGoValidation)

	cfg = apply(WithOCPPGoValidation(), WithLenientSchema())
	require.False(t, cfg.ocppGoValidation, "WithLenientSchema listed afterwards brings back gocpp's broader repairs")

	cfg = apply(WithLenientSchema(), WithOCPPGoValidation())
	require.True(t, cfg.ocppGoValidation)
}

// WithOCPPGoCompat documents the options it is shorthand for.
func TestOCPPGoCompatComposition(t *testing.T) {
	cfg := apply(WithOCPPGoCompat())
	d := cfg.dispatcher
	require.Equal(t, dispatcher.SchemaModeLenient, d.SchemaMode)
	require.True(t, cfg.ocppGoValidation)
	require.True(t, d.AnswerInvalidResponse)
	require.NotNil(t, d.ErrorCodeMapper)
	require.Equal(t, dispatcher.MessageIDDrop, d.MessageIDPolicy)
	require.True(t, cfg.timeEncoding.UTC)
	require.Equal(t, schema.TimePrecisionSeconds, cfg.timeEncoding.Precision)
	require.EqualValues(t, -1, d.MaxMessageSize)

	// "Options listed after it win."
	cfg = apply(WithOCPPGoCompat(), WithMaxMessageSize(100), WithMessageIDPolicy(dispatcher.MessageIDAccept))
	require.EqualValues(t, 100, cfg.dispatcher.MaxMessageSize)
	require.Equal(t, dispatcher.MessageIDAccept, cfg.dispatcher.MessageIDPolicy)
	// ... and an option listed before it is overridden by it.
	cfg = apply(WithMaxMessageSize(100), WithOCPPGoCompat())
	require.EqualValues(t, -1, cfg.dispatcher.MaxMessageSize)
}

func TestNewClientTimeEncodingWiresOutboundTransform(t *testing.T) {
	reg := testSchemaRegistry(t, "ChangeConfiguration")
	withEnc := NewClient("CP", "ws://x.invalid", WithSchemaRegistry(reg), WithTimeEncoding(schema.TimeEncoding{UTC: true}))
	require.NotNil(t, withEnc.cfg.dispatcher.OutboundTransform)
	// An action without a registered schema is passed through unchanged.
	out, err := withEnc.cfg.dispatcher.OutboundTransform("1.6", "NoSuchAction", "request", []byte(`{"a":1}`))
	require.NoError(t, err)
	require.JSONEq(t, `{"a":1}`, string(out))

	// No registry or a zero encoding: nothing is installed.
	require.Nil(t, NewClient("CP", "ws://x.invalid", WithTimeEncoding(schema.TimeEncoding{UTC: true})).cfg.dispatcher.OutboundTransform)
	require.Nil(t, NewClient("CP", "ws://x.invalid", WithSchemaRegistry(reg)).cfg.dispatcher.OutboundTransform)
}

func TestDialOptionsHeadersAndAuth(t *testing.T) {
	cfg := apply(WithHTTPHeader("X-A", "1"), WithHTTPHeader("X-A", "2"), WithBasicAuth("u", "p"))
	opts := cfg.dialOptions()
	require.Equal(t, []string{"1", "2"}, opts.HTTPHeader.Values("X-A"), "WithHTTPHeader appends")
	require.Equal(t, "Basic dTpw", opts.HTTPHeader.Get("Authorization"))
	// dialOptions hands out a copy: mutating it does not change the config.
	opts.HTTPHeader.Set("X-A", "mutated")
	require.Equal(t, []string{"1", "2"}, cfg.httpHeader.Values("X-A"))

	// A password alone still triggers Basic auth (empty user).
	require.Equal(t, "Basic OnB3", apply(WithBasicAuth("", "pw")).dialOptions().HTTPHeader.Get("Authorization"))
	// No credentials and no headers: no header map at all.
	require.Nil(t, apply().dialOptions().HTTPHeader)
	require.Equal(t, []string{"ocpp1.6"}, apply().dialOptions().Subprotocols)
}
