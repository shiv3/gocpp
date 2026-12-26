package cp

import (
	"crypto/tls"
	"log/slog"
	"net/http"
	"time"

	"github.com/shiv3/gocpp/core/clock"
	"github.com/shiv3/gocpp/core/dispatcher"
	"github.com/shiv3/gocpp/core/observability"
	"github.com/shiv3/gocpp/core/ocppj/signing"
	"github.com/shiv3/gocpp/core/schema"
	"github.com/shiv3/gocpp/core/transport"
	"github.com/shiv3/gocpp/internal/actionset"
)

type clientConfig struct {
	// lenientTimeLocation interprets zone-less date-times in lenient mode (nil = UTC).
	lenientTimeLocation *time.Location
	// ocppGoValidation selects ocpp-go's validation policy within lenient mode.
	ocppGoValidation bool
	dispatcher       dispatcher.Config
	// timeEncoding rewrites outbound date-times (zero = untouched).
	timeEncoding         schema.TimeEncoding
	subProtocols         []string
	compressionMode      transport.CompressionMode
	heartbeatInterval    time.Duration
	basicAuthUser        string
	basicAuthPass        string
	httpHeader           http.Header
	tlsConfig            *tls.Config
	offlineQueueCapacity int
	retryInFlight        bool
	reconnectInitial     time.Duration
	reconnectMax         time.Duration
	reconnectMaxElapsed  time.Duration
	retryBackOff         *RetryBackOff
	onConnect            func()
	onDisconnect         func(error)
	onReconnect          func()
	registry             *schema.Registry
}

func defaultClientConfig() clientConfig {
	return clientConfig{
		dispatcher:      defaultDispatcherConfig(),
		subProtocols:    []string{"ocpp1.6"},
		compressionMode: transport.CompressionNoContextTakeover,
	}
}

// Option configures a Client.
type Option interface{ apply(*clientConfig) }

type optionFunc func(*clientConfig)

func (f optionFunc) apply(c *clientConfig) { f(c) }

// WithSubProtocols sets offered subprotocols.
func WithSubProtocols(p ...string) Option {
	return optionFunc(func(c *clientConfig) { c.subProtocols = p })
}

// WithCompression sets the RFC 7692 permessage-deflate mode for the dial.
// Defaults to transport.CompressionNoContextTakeover; pass
// transport.CompressionDisabled to opt out.
func WithCompression(m transport.CompressionMode) Option {
	return optionFunc(func(c *clientConfig) { c.compressionMode = m })
}

// WithHandlerPool runs inbound handlers on the resident workers of pool when one
// is idle, and on a new goroutine otherwise (see csms.WithHandlerPool). The
// caller owns the pool and closes it after the client is closed.
func WithHandlerPool(pool *dispatcher.HandlerPool) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.HandlerPool = pool })
}

// WithSigner signs outbound CALL/SEND messages (OCPP 2.1 Signed Messages).
func WithSigner(s *signing.Signer) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.Signer = s })
}

// WithVerifier verifies inbound signed CALL/SEND messages.
func WithVerifier(v *signing.Verifier) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.Verifier = v })
}

// WithRequireSignature rejects inbound signed messages that fail verification
// instead of unwrapping and processing them.
func WithRequireSignature(require bool) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.RequireSignatureVerification = require })
}

// WithLogger sets the structured logger.
func WithLogger(l *slog.Logger) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.Logger = l })
}

// WithClock runs the client's protocol timers on c instead of the wall clock:
// the call timeout, the automatic Heartbeat, the reconnect back-off wait, the
// read-idle watchdog, WebSocket ping pacing and the offline queue's call
// timeout. A simulator that fast-forwards time passes its clock here. The
// connection's write timeout, the pong wait and the dial and TLS handshake
// timeouts stay on wall time, because they bound real network I/O. Nil is the
// wall clock. See docs/simulated-time.md.
func WithClock(c clock.Clock) Option {
	return optionFunc(func(cfg *clientConfig) { cfg.dispatcher.Clock = c })
}

// WithCallTimeout sets the per-call timeout.
func WithCallTimeout(d time.Duration) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.CallTimeout = d })
}

// WithHeartbeatInterval sets the OCPP Heartbeat interval.
func WithHeartbeatInterval(d time.Duration) Option {
	return optionFunc(func(c *clientConfig) { c.heartbeatInterval = d })
}

// WithWebSocketPingInterval sets the transport ping interval.
func WithWebSocketPingInterval(d time.Duration) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.PingInterval = d })
}

// WithWebSocketPongWait sets the transport pong timeout.
func WithWebSocketPongWait(d time.Duration) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.PongWait = d })
}

// WithWebSocketReadTimeout sets the read idle timeout: the connection is closed
// if no inbound frame (data, ping, or pong) arrives within d. 0 disables it.
func WithWebSocketReadTimeout(d time.Duration) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.ReadTimeout = d })
}

// WithSerializedCalls limits outbound OCPP Calls to one outstanding request per
// connection (OCPP 1.6J §4.1.1, 2.0.1 Part 4 §4.1). This is the default; the
// option only re-enables it after WithConcurrentCalls.
func WithSerializedCalls() Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.SerializeOutboundCalls = true })
}

// WithConcurrentCalls lifts the one-outstanding-CALL rule: every Call is written
// at once. This violates OCPP's synchronicity requirement and some charge points
// misbehave or drop requests; use it only for peers known to cope, or in tests.
func WithConcurrentCalls() Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.SerializeOutboundCalls = false })
}

// WithHandlerTimeout bounds every inbound handler: its context gets this
// deadline (default 60s, 0 = none). A handler that returns the context's
// deadline error is answered with an InternalError CALLERROR. The deadline is
// cooperative; the handler must honor ctx. Handler contexts are not cancelled
// when the connection drops, so work in flight (e.g. a database write) can
// finish; a handler that wants to stop on disconnect watches ConnDone(ctx).
func WithHandlerTimeout(d time.Duration) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.HandlerTimeout = d })
}

// WithMaxMessageSize sets the largest inbound WebSocket message accepted, in
// bytes (default 1 MiB); a larger message closes the connection with status
// 1009. n <= 0 keeps the default; see WithUnlimitedMessageSize for no limit.
func WithMaxMessageSize(n int64) Option {
	return optionFunc(func(c *clientConfig) {
		if n > 0 {
			c.dispatcher.MaxMessageSize = n
		}
	})
}

// WithMaxBadFrames closes the connection once the CSMS has sent n bad frames
// within window: frames that are not valid OCPP-J, have an unsupported
// MessageTypeId, or are CALLs with a bad message id, a payload that fails schema
// validation or one that cannot be decoded. The close frame carries 1008 (policy
// violation). window <= 0 counts over the life of the connection. n <= 0, the
// default, never closes. Bad frames are counted in the metric
// gocpp_bad_frames_total (observability.BadFrameMetrics) either way. Schema
// failures only occur when schema validation is on (see WithStrictSchema, WithTolerantSchema).
func WithMaxBadFrames(n int, window time.Duration) Option {
	return optionFunc(func(c *clientConfig) {
		c.dispatcher.MaxBadFrames = n
		c.dispatcher.BadFrameWindow = window
	})
}

// WithInboundRateLimit limits the CALLs and SENDs one peer may send on a
// connection to perSecond, with a burst allowance (burst < 1 means
// max(1, ceil(perSecond))). Over the limit the CALL is answered with a
// GenericError CALLERROR "rate limit exceeded" and its handler does not run (a
// SEND is dropped); see WithInboundRateLimitAction for closing instead.
// Responses are never limited. perSecond <= 0, the default, is unlimited.
// Refusals are counted by observability.RateLimitMetrics
// (gocpp_inbound_rate_limited_total).
func WithInboundRateLimit(perSecond float64, burst int) Option {
	return optionFunc(func(c *clientConfig) {
		c.dispatcher.InboundRate = perSecond
		c.dispatcher.InboundBurst = burst
	})
}

// WithInboundRateLimitAction chooses what happens over the WithInboundRateLimit:
// dispatcher.RateLimitReject (default) answers the CALL with a CALLERROR,
// dispatcher.RateLimitClose closes the connection with 1008 (policy violation).
func WithInboundRateLimitAction(a dispatcher.RateLimitAction) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.InboundRateAction = a })
}

// WithValidateErrorCodes checks CALLERROR codes against the set the connection's
// OCPP version defines (ocppj.ValidErrorCode). A code a handler returns that the
// version does not define (a 2.x-only code on 1.6, a typo) is sent as
// GenericError, the original code kept in the description; a CALLERROR received
// with an undefined code is logged and delivered unchanged. Off by default.
func WithValidateErrorCodes() Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.ValidateErrorCodes = true })
}

// WithUnlimitedMessageSize removes the inbound WebSocket message size limit,
// as upstream ocpp-go v0.19.0 has none. Part of WithOCPPGoCompat and not
// recommended on an internet-facing endpoint: a peer can then make this process
// buffer a message of any size. Prefer a larger WithMaxMessageSize.
func WithUnlimitedMessageSize() Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.MaxMessageSize = -1 })
}

// WithRejectDuplicateCalls answers an inbound CALL whose message id is still
// queued or being handled on the same connection with a GenericError CALLERROR
// instead of running its handler a second time (OCPP 2.0.1 Part 4 §4.2.3:
// "an existing call with the same unique identifier is being handled already").
// A peer may retry a timed-out CALL with the same id (Part 4 §4.1.4, OCPP-J 1.6
// errata 3.1); without this option such a retry runs the operation twice, for
// example two StartTransaction ids. The id is free again once the first CALL
// was answered. An ErrorCodeMapper sees dispatcher.ErrorSourceDuplicateMessageID.
// Off by default.
func WithRejectDuplicateCalls() Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.RejectDuplicateInboundCalls = true })
}

// WithOrderedInbound handles the inbound CALLs and SENDs of one connection
// strictly one after the other, in arrival order, and answers them in that
// order (dispatcher.Config.MaxConcurrentHandlers = 1; the default runs up to 16
// at once per connection). A conforming peer has at most one CALL outstanding
// (OCPP 2.0.1 Part 4 §4.1.1), so this costs it nothing; it matters when the
// peer sends its next CALL after its own timeout while the previous handler
// still runs, or sends 2.1 SENDs, and the application relies on processing
// order (TransactionEvent seqNo, "last status wins").
// Frames that arrive while a handler runs wait in the inbound queue
// (WithInboundQueueSize); once it is full the reader stops. Off by default.
func WithOrderedInbound() Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.MaxConcurrentHandlers = 1 })
}

// WithInboundQueueSize sets the depth of the per-connection queue between the
// socket reader and the handler dispatcher (default 4). The queue only fills
// while all handler slots are busy; once it is full the reader stops, so replies
// on that connection wait too. Raise it for handlers that block for long, for
// example while awaiting a reply to a Call they sent to the peer. n <= 0 keeps
// the default.
func WithInboundQueueSize(n int) Option {
	return optionFunc(func(c *clientConfig) {
		if n > 0 {
			c.dispatcher.InboundQueueSize = n
		}
	})
}

// WithOutboundQueueSize has no effect: connections no longer have an outbound
// queue (senders write under a per-connection FIFO lock).
//
// Deprecated: remove the option.
func WithOutboundQueueSize(n int) Option {
	return optionFunc(func(c *clientConfig) {
		if n > 0 {
			c.dispatcher.OutboundQueueSize = n
		}
	})
}

// WithAsyncQueueSize bounds the per-connection queue of Calls (sync and async)
// waiting for the outstanding-call slot (default 64). Waiting beyond it fails at
// once with ocppj.ErrQueueFull. Unused with WithConcurrentCalls.
func WithAsyncQueueSize(n int) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.AsyncQueueSize = n })
}

// WithOfflineQueue enables a bounded FIFO queue for CP-originated calls while disconnected.
func WithOfflineQueue(capacity int) Option {
	return optionFunc(func(c *clientConfig) {
		if capacity <= 0 {
			c.offlineQueueCapacity = 0
			return
		}
		c.offlineQueueCapacity = capacity
		c.dispatcher.SerializeOutboundCalls = true
	})
}

// WithRetryInFlightCalls makes the offline queue re-send a CALL that was already
// in-flight when the connection dropped, instead of failing it. Off by default:
// OCPP gives no idempotency guarantee, so an in-flight CALL the peer may already
// have received fails with ocppj.ErrConnClosed rather than risk double execution.
// Only affects connections using WithOfflineQueue.
func WithRetryInFlightCalls() Option {
	return optionFunc(func(c *clientConfig) { c.retryInFlight = true })
}

// WithReconnectBackoff tunes the exponential backoff Run uses between connection
// attempts: the first delay (initial), the cap on any delay (maxInterval), and how long
// Run keeps failing to connect before it gives up and returns (maxElapsed).
// A zero initial or maxInterval keeps the default (500ms / 60s); a zero maxElapsed, the
// default, means Run retries until its context is cancelled. The schedule
// restarts after every successful connection.
func WithReconnectBackoff(initial, maxInterval, maxElapsed time.Duration) Option {
	return optionFunc(func(c *clientConfig) {
		c.reconnectInitial = initial
		c.reconnectMax = maxInterval
		c.reconnectMaxElapsed = maxElapsed
	})
}

// WithOnConnect registers a callback fired after a successful connection.
func WithOnConnect(fn func()) Option {
	return optionFunc(func(c *clientConfig) { c.onConnect = fn })
}

// WithOnDisconnect registers a callback fired after the active connection drops.
func WithOnDisconnect(fn func(error)) Option {
	return optionFunc(func(c *clientConfig) { c.onDisconnect = fn })
}

// WithOnReconnect registers a callback fired after Run re-establishes a dropped connection.
func WithOnReconnect(fn func()) Option {
	return optionFunc(func(c *clientConfig) { c.onReconnect = fn })
}

// WithBasicAuth sets HTTP Basic authentication for the WebSocket dial.
func WithBasicAuth(username, password string) Option {
	return optionFunc(func(c *clientConfig) {
		c.basicAuthUser = username
		c.basicAuthPass = password
	})
}

// WithHTTPHeader appends an HTTP header to the WebSocket dial request.
func WithHTTPHeader(key, value string) Option {
	return optionFunc(func(c *clientConfig) {
		if c.httpHeader == nil {
			c.httpHeader = make(http.Header)
		}
		c.httpHeader.Add(key, value)
	})
}

// WithTLSConfig sets the TLS configuration used by the WebSocket dial.
func WithTLSConfig(cfg *tls.Config) Option {
	return optionFunc(func(c *clientConfig) { c.tlsConfig = cfg })
}

// WithSchemaRegistry sets the schema registry used for first-layer validation.
func WithSchemaRegistry(r *schema.Registry) Option {
	return optionFunc(func(c *clientConfig) { c.registry = r })
}

// WithStrictSchema controls whether schema validation failures reject the message.
// Passing false turns schema validation off. If WithStrictSchema and
// WithTolerantSchema are both used, the last option in the list wins.
func WithStrictSchema(strict bool) Option {
	return optionFunc(func(c *clientConfig) {
		if strict {
			c.dispatcher.SchemaMode = dispatcher.SchemaModeStrict
		} else {
			c.dispatcher.SchemaMode = dispatcher.SchemaModeOff
		}
	})
}

// WithValidation sets the schema registry and the validation mode in one
// option, so neither half can be forgotten: a mode without a registry validates
// nothing, and a registry without a mode validates nothing either (validation is
// off by default, see the README "Validation" section). With validation off, a
// required field the peer left out decodes as its Go zero value (connectorId 0,
// which OCPP 1.6 reads as "the whole charge point"), although OCPP-J 1.6 §4.2.3
// and OCPP 2.0.1 Part 4 §4.2.3 expect a CALLERROR for a missing mandatory field.
// mode is dispatcher.SchemaModeStrict, SchemaModeLenient, SchemaModeTolerant or
// SchemaModeOff; the last schema option in the list wins, as with
// WithStrictSchema, WithLenientSchema and WithTolerantSchema.
//
//	reg := schema.NewRegistry()
//	_ = v201.RegisterSchemas(reg)
//	client := cp.NewClient("CP1", url, cp.WithValidation(reg, dispatcher.SchemaModeStrict))
func WithValidation(reg *schema.Registry, mode dispatcher.SchemaMode) Option {
	return optionFunc(func(c *clientConfig) {
		c.registry = reg
		c.dispatcher.SchemaMode = mode
		if mode == dispatcher.SchemaModeLenient {
			c.ocppGoValidation = false
		}
	})
}

// WithTolerantSchema enables schema validation that logs validation failures
// but continues processing messages. If WithStrictSchema and WithTolerantSchema
// are both used, the last option in the list wins.
func WithTolerantSchema() Option {
	return optionFunc(func(c *clientConfig) {
		c.dispatcher.SchemaMode = dispatcher.SchemaModeTolerant
	})
}

// WithOutboundValidation controls whether payloads this side produces (replies of
// registered handlers, typed and raw outbound Calls and Sends) go through schema
// validation. The default is true. Passing false skips validation, and the lenient
// repairs (enum case, timestamp and number coercion), for those payloads only:
// inbound messages, including the CALLRESULT answering your own call, are validated
// as configured. Typed message structs generated from the schemas rarely produce an
// invalid payload, so turning this off removes a validation pass per message at
// high request rates; keep it on while developing handlers that build raw payloads.
func WithOutboundValidation(on bool) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.SkipOutboundValidation = !on })
}

// WithLenientSchema enables lenient JSON-Schema validation: structurally broken
// messages are rejected, while benign violations are logged and passed, and
// enum case mismatches are normalized to canonical values. Last-wins with
// WithStrictSchema / WithTolerantSchema.
func WithLenientSchema() Option {
	return optionFunc(func(c *clientConfig) {
		c.dispatcher.SchemaMode = dispatcher.SchemaModeLenient
		c.ocppGoValidation = false
	})
}

// WithOCPPGoValidation validates inbound messages the way upstream ocpp-go
// v0.19.0 effectively does, which is the validation of WithOCPPGoCompat: schema
// violations reject the message (wrong types, enum values including their case,
// out of range or over-long values, missing properties) except for what ocpp-go
// accepts too: unknown properties, a null payload, a zone-less date-time and
// structured JSON in a DataTransfer "data" property. WithLenientSchema, listed
// afterwards, brings back gocpp's broader repairs. Needs WithSchemaRegistry.
func WithOCPPGoValidation() Option {
	return optionFunc(func(c *clientConfig) {
		c.dispatcher.SchemaMode = dispatcher.SchemaModeLenient
		c.ocppGoValidation = true
	})
}

// WithFrameObserver installs a callback that sees every raw OCPP-J frame,
// inbound (after read, including unparsable frames) and outbound (after the
// write attempt, with the error if it failed). It runs inline on the
// connection's reader/writer goroutine, so it must be fast and must not block;
// panics are recovered. See observability.SlogFrameObserver.
func WithFrameObserver(fn observability.FrameObserver) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.FrameObserver = fn })
}

// WithAnswerInvalidResponses makes the client answer a CALLRESULT that fails
// validation with a CALLERROR carrying the request's message id (OCPP 1.6 and
// 2.0.1), as ocpp-go does; the caller's request still fails at once. Part of
// WithOCPPGoCompat. Off by default: the failure stays local and the peer hears
// nothing. WithAnswerInvalidResponses(false) turns it off again.
func WithAnswerInvalidResponses(on bool) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.AnswerInvalidResponse = on })
}

// WithLenientTimeLocation sets the location in which lenient mode interprets
// date-times that carry no zone designator ("2023-10-19T15:28:07"). Default UTC.
// It has no effect outside lenient mode.
func WithLenientTimeLocation(loc *time.Location) Option {
	return optionFunc(func(c *clientConfig) { c.lenientTimeLocation = loc })
}

// WithTimeEncoding controls how date-time values are written on the wire in
// every outbound message (CALL, CALLRESULT, SEND): convert to UTC and/or fix the
// number of fractional-second digits, for chargers that reject fractional
// seconds or a non-UTC offset. The zero value (the default) leaves values as the
// message types encode them. Fields are found through the schema registry, so it
// needs WithSchemaRegistry; messages without a registered schema are sent
// unchanged.
func WithTimeEncoding(e schema.TimeEncoding) Option {
	return optionFunc(func(c *clientConfig) { c.timeEncoding = e })
}

// WithErrorCodeMapper overrides the CALLERROR code (or suppresses the reply) for
// errors gocpp generates itself: unknown action, schema rejection, undecodable
// payload, malformed frame, unsupported message type. It never sees errors a
// handler returns. dispatcher.OCPPGoErrorCodeMapper is a ready-made mapper.
func WithErrorCodeMapper(m dispatcher.ErrorCodeMapper) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.ErrorCodeMapper = m })
}

// WithMessageIDPolicy sets how an inbound CALL whose message id is empty or
// longer than 36 characters (the OCPP-J limit) is handled. The default,
// dispatcher.MessageIDAuto, rejects under WithStrictSchema(true) and accepts
// (logging a warning) otherwise.
func WithMessageIDPolicy(p dispatcher.MessageIDPolicy) Option {
	return optionFunc(func(c *clientConfig) { c.dispatcher.MessageIDPolicy = p })
}

// WithOCPPGoCompat makes the client reproduce the charger-visible behaviour of
// upstream ocpp-go v0.19.0 where gocpp differs, for simulators and test rigs that
// were written against it. It is shorthand for, in order:
//
//   - WithOCPPGoValidation(): ocpp-go's validation instead of WithLenientSchema()
//   - WithAnswerInvalidResponses(true): an invalid CALLRESULT is answered with a CALLERROR
//   - WithErrorCodeMapper(dispatcher.OCPPGoErrorCodeMapper())
//   - WithMessageIDPolicy(dispatcher.MessageIDDrop)
//   - WithTimeEncoding(UTC, whole seconds)
//   - WithUnlimitedMessageSize(): ocpp-go reads without a size limit
//   - WithWebSocketPingInterval(54s): ocpp-go's client ping interval (pong wait and read timeout already match)
//
// WithMaxMessageSize(n) puts a limit back. Options listed after it win. The
// lenient schema mode and the time encoding need WithSchemaRegistry.
func WithOCPPGoCompat() Option {
	return optionFunc(func(c *clientConfig) {
		for _, o := range []Option{
			WithOCPPGoValidation(),
			WithAnswerInvalidResponses(true),
			WithErrorCodeMapper(dispatcher.OCPPGoErrorCodeMapper()),
			WithMessageIDPolicy(dispatcher.MessageIDDrop),
			WithTimeEncoding(schema.TimeEncoding{UTC: true, Precision: schema.TimePrecisionSeconds}),
			WithUnlimitedMessageSize(),
			WithWebSocketPingInterval(54 * time.Second),
		} {
			o.apply(c)
		}
	})
}

// defaultDispatcherConfig is dispatcher.DefaultConfig with the action set of
// each OCPP version, so a defined action without a handler is answered
// NotSupported and an unknown one NotImplemented.
func defaultDispatcherConfig() dispatcher.Config {
	d := dispatcher.DefaultConfig()
	d.KnownAction = actionset.Known
	return d
}

// warnSchemaModeWithoutRegistry logs once, at construction, that a schema mode
// was asked for but no registry was given, so nothing will be validated.
func warnSchemaModeWithoutRegistry(l *slog.Logger, reg *schema.Registry, mode dispatcher.SchemaMode) {
	if reg != nil || mode == dispatcher.SchemaModeOff || l == nil {
		return
	}
	l.Warn("schema validation mode set without a schema registry: nothing is validated (use WithValidation or WithSchemaRegistry)")
}
