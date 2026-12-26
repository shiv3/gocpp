# Changelog

All notable changes to this project are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/) and this project adheres to
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Fixed

- The same race in cluster and gateway mode: a session displaced by a newer one (session
  registry reconcile, or the gateway's `ControlReplaced`) failed the calls pending on it as
  "replaced" even when their answers were already on the socket. The old socket now gets the
  same bounded wait (100 ms) on its own goroutine, so neither the reconcile loop, the link,
  nor other stations are delayed.
- A charge point that answered a CALL (Reset) and reconnected at once could make the CSMS
  report that CALL as failed with "connection replaced by a newer connection": the answer was
  already on the old socket but not yet read when the new connection replaced it. A replacing
  connection now waits, at most 100 ms, for the calls pending on the old one to be answered
  (it ends as soon as they are, or the old socket fails); a silent old socket delays the new
  connection by at most that bound.
- The frame observer (`csms.WithFrameObserver`, and the `--trace-output` of gocpp-csms and
  gocpp-gateway built on it) could report an outgoing frame after the frame the peer sent in
  answer to it (a CALLRESULT before its CALL). Outgoing frames are now observed before they
  are written. A frame whose write then fails is reported a second time with `Err` set (the
  trace records it with `writeError`); a result never appears without its call.

### Added

- `csms.ReplyDone(ctx, fn)` / `dispatcher.ReplyDone`: run `fn(written)` exactly once when the
  reply to the inbound CALL has been dealt with, on every outcome: `written` is true if the
  CALLRESULT was written, false for a CALLERROR, a failed write or no reply. It runs on the
  handler's goroutine, also after the connection ended, so work that must become visible only
  after the answer is on the wire (events for other systems) is neither early nor lost.
  `AfterReply` stays as it was (only after a written CALLRESULT, on its own goroutine).
- OCPP 1.6: `CsChargingProfiles.ToChargingProfile`, `ChargingProfile.ToCsChargingProfiles`,
  `NewSetChargingProfileRequest` and `RemoteStartTransactionRequest.WithChargingProfile`
  convert the charging profile between SetChargingProfile and RemoteStartTransaction,
  whose generated types carry the same fields under different enum types. The
  generated types are unchanged.
- Run at simulated or accelerated time (docs/simulated-time.md): new `core/clock`
  package (`Clock`, `Real`, `Manual` for tests, `WithTimeout`), `WithClock` on
  `csms` and `cp`, `dispatcher.Config.Clock`, `dispatcher.NowFromContext` /
  `csms.NowFromContext` for handlers, and `Server.Clock()` / `Client.Clock()`. Call
  and handler timeouts, the read-idle watchdog, ping pacing, Heartbeat, reconnect
  back-off, rate limits, the gateway auth cache and edge Heartbeat answers follow
  the clock. Additive: the default is the wall clock and behaviour is unchanged.
- Trace recording as Open OCPP Trace v1.1 JSONL (docs/trace-recording.md):
  `--trace-output` on `gocpp-csms serve` and `gocpp-gateway serve`, and the
  `gocpp-trace-proxy` command, a transparent recording proxy for stations talking
  to any CSMS (Authorization never written, `--redact-idtags`). No exported API
  changes: the writer lives in `internal/octrace`.

## [0.5.0] - 2026-12-25

Modules tagged with this release: `addons/link-grpc`, `addons/link-nats`,
`addons/registry-redis`, `addons/rollout`, `cmd/gocpp-gateway` and `cmd/gocppctl` at
`v0.5.0`; `addons/router-redis` at `v0.2.0`; `addons/router-nats` and
`addons/router-temporal` at `v0.1.2`. The drop-in for ocpp-go follows as
`compat/ocppgo/v0.19.0-gocpp.4`.

Defaults that change on upgrade (details in the entries below):

- OCPP 2.0.1 / 2.1 date-times written by the typed APIs are UTC with at most three
  fractional digits. 1.6 is unchanged.
- An action the OCPP version defines but that has no handler is answered `NotSupported`,
  not `NotImplemented`. To keep the old code: `WithErrorCodeMapper` returning
  `NotImplemented` for `ErrorSourceUnknownAction`.
- Schema rejections carry a short `errorDescription`; every description is cut to 255 bytes.
- A 401 from `auth.BasicAuth` carries `WWW-Authenticate`.
- A subprotocol offered in another case (`OCPP1.6`) runs as the matching OCPP version.
- The WebSocket ping interval is 30 s instead of 54 s.
- After the caller's context ends, a CALL that was sent keeps its slot until the answer
  or the call timeout.
- A frame that is not valid JSON is answered instead of only logged.
- Strict schema validation is stricter about date-times, exact integers and data after
  the JSON value.
- API: a `schema.ViolationError` value can no longer be compared with `==`; pointers can.

### Added

- `gocpp-csms serve --basic-auth-strict-username` (`GOCPP_CSMS_BASIC_AUTH_STRICT_USERNAME`): `--basic-auth-file` and hosted private mode refuse an HTTP Basic Auth username other than the charge point id with 401, as OCPP 2.0.1/2.1 Part 2 A00.FR.204 and A00.FR.207 (and OCPP-J 1.6 §6.2.2) specify. Default off keeps checking the password only.
- `gocpp-csms serve --id-token-groups` (`GOCPP_CSMS_ID_TOKEN_GROUPS`): a `token=group` list answered as `parentIdTag` (1.6) or `groupIdToken` of type `Central` (2.x) in Authorize, 1.6 StartTransaction and 2.x TransactionEvent. Default empty answers no group.
- `gocpp-csms serve --controller-known-from-registry` (`GOCPP_CSMS_CONTROLLER_KNOWN_FROM_REGISTRY`): with `--controller-boot-policy` and `--hosted`, charge points registered in the hosted registry are known to the boot policy as well as those in `--controller-known-cps`. Default off keeps the boot policy unchanged.
- `gocpp-csms serve --id-token-evses` (`GOCPP_CSMS_ID_TOKEN_EVSES`): a `token=1+2` / `token=none` list answered as `idTokenInfo.evseId` (or status `NotAtThisLocation` for `none`) in 2.x Authorize and TransactionEvent. 1.6 ignores it; default empty answers no `evseId`.
- `gocpp-csms serve --data-transfer-vendors` (`GOCPP_CSMS_DATA_TRANSFER_VENDORS`): `vendorId[=messageId+messageId]` entries; a listed vendor's DataTransfer is answered `Accepted`, or `UnknownMessageId` for a messageId outside its list. Default empty keeps `UnknownVendorId` for every DataTransfer.
- `gocpp-csms serve --tariff-per-kwh` (`GOCPP_CSMS_TARIFF_PER_KWH`): the answer to a 2.x TransactionEvent `Ended` carries `totalCost`, `0.00` for price `0` (free) or the metered energy times the price. Default empty answers no `totalCost`.
- `gocpp-csms serve --boot-statuses` (`GOCPP_CSMS_BOOT_STATUSES`): `cpId=Pending[:N]` / `cpId=Rejected[:N]` answered in BootNotification (in every boot or the first N); until accepted, other 2.x CALLs from that charge point get `SecurityError`, except while Pending the messages the CSMS triggered (TriggerMessage, GetBaseReport, GetReport). Default empty keeps every boot `Accepted`.
- `csms.WithRejectDuplicateCalls` / `cp.WithRejectDuplicateCalls` (`dispatcher.Config.RejectDuplicateInboundCalls`): an inbound CALL whose message id is still queued or being handled on the same connection is answered with a GenericError CALLERROR instead of running its handler a second time (OCPP 2.0.1 Part 4 §4.2.3). A peer may retry a timed-out CALL with the same id (§4.1.4, OCPP-J 1.6 errata 3.1); without the option such a retry runs the operation twice. New `dispatcher.ErrorSourceDuplicateMessageID` for an `ErrorCodeMapper`. Off by default.
- `csms.WithOrderedInbound` / `cp.WithOrderedInbound`: the inbound CALLs and SENDs of one connection are handled one after the other in arrival order and answered in that order (`MaxConcurrentHandlers = 1`; the default runs up to 16 at once and a slow handler is overtaken). A peer may send its next CALL after its own timeout (OCPP 2.0.1 Part 4 §4.1.1), and 2.1 SENDs are unanswered. On a gateway it also forwards one CALL of a charger at a time. `dispatcher.Config.MaxConcurrentHandlers` and ADR 0006 now document the ordering. Off by default.
- Upgrade refusals: `auth.ErrUnknownStation` makes the server answer HTTP 404 (OCPP-J 1.6 §3.2, OCPP 2.0.1 Part 4 §3.2: an unrecognised charging station identifier SHOULD get 404) and `auth.ErrForbidden` 403, also when wrapped and in the processing tier of a gateway; any other authenticator error stays 401. A 401 from `auth.BasicAuth` now carries `WWW-Authenticate: Basic realm="OCPP", charset="UTF-8"` (RFC 7235 §3.1), so HTTP clients that send credentials only after a challenge can authenticate. New `auth.HTTPStatus` and `auth.Challenger`.
- `core/security`: TLS configurations for OCPP Security Profiles 2 and 3 (OCPP 2.0.1 Part 2 §A00). `ServerConfig` (TLS 1.2 minimum, the four A00.FR.318 cipher suites including `TLS_RSA_WITH_AES_128/256_GCM_*`, which Go disables unless listed, certificate selection by key type that works with Common-Name-only certificates, required client certificates for profile 3, A00.FR.502/503 key size check), `ClientConfig` and `VerifyCSMSCertificate` (path check plus Common Name match, A00.FR.308/309, which Go's verifier rejects as "legacy Common Name"), `CheckCSMSName`, `CheckStationCertificate` (O and CN, A00.FR.404/405) and `CheckKeyStrength`. Additive; nothing uses it by default.
- `csms.WithValidation(reg, mode)` / `cp.WithValidation(reg, mode)`: the schema registry and the validation mode in one option. `NewServer`/`NewClient` log a warning when a schema mode is set without a registry (nothing is validated then). README "Validation" explains what the default (off) does to a missing required field: it decodes as the Go zero value, for example connector 0. The default is unchanged.
- `cp.Client.SetHeartbeatInterval` and `cp.Client.SetPingInterval`: change the automatic Heartbeat interval and the WebSocket ping interval at run time, on the live connection and every later one; 0 stops either. A station applies the `interval` of an accepted BootNotificationResponse (OCPP 2.0.1 Part 2 B01.FR.04) or a written `WebSocketPingInterval` (OCPP 2.0.1 Part 4 §8.4, OCPP-J 1.6 §7) without rebuilding the client. New `dispatcher.Conn.SetPingInterval`. A client without a heartbeat interval still starts no heartbeat goroutine.
- `cp.WithRetryBackOff(cp.RetryBackOff{WaitMinimum, RandomRange, RepeatTimes})` and `Client.SetRetryBackOff`: `Run` reconnects on the OCPP schedule (OCPP 2.0.1 Part 4 §5.4 with the RetryBackOffWaitMinimum, RetryBackOffRandomRange and RetryBackOffRepeatTimes variables of §8.1-8.3): first wait the minimum plus a random part, doubled after each failure at most RepeatTimes times, a new random part on every attempt, reset after a successful connection; a change applies from the next attempt. The default exponential back-off (`WithReconnectBackoff`) is unchanged.
- Generated enum types for OCPP 2.0.1 and 2.1 (`v201/messages/enums.go`, `v21/messages/enums.go`, 88 and 110 types) and for the `$ref` enums of the 1.6 security extension: one named string type per schema `...EnumType` definition with a constant per value and `Valid()`, as ADR 0003 promised. The constants are untyped, so `Status: messages.RegistrationStatusEnumTypeAccepted` assigns to the existing `string` fields; `messages.RegistrationStatusEnumType(resp.Status).Valid()` checks a received value. Field types are unchanged.
- `auth.BasicAuthStrict`: `auth.BasicAuth` that also requires the Basic username to equal the charge point id (OCPP 2.0.1 Part 2 A00.FR.204, A00.FR.207). `auth.BasicAuth` is unchanged and still checks the password only.
- `gocpp-csms serve --id-token-statuses` (`GOCPP_CSMS_ID_TOKEN_STATUSES`): a `token=status` list answered instead of `Accepted` in Authorize, 1.6 StartTransaction and 2.x TransactionEvent. Tokens match case-insensitively; a status a 1.6 connection does not define is answered `Invalid`. Default empty keeps every token `Accepted`.
- CI job `test-32bit`: `go vet` and the test suite of the root module under `GOARCH=386`, and a `GOARCH=arm` build, so 32-bit overflows and 64-bit atomic alignment faults are caught.
- `addons/router-redis`: `WithMaxConcurrentRequests` (default 256) bounds the remote requests `ServeRemote` runs at once; it used to start an unbounded goroutine per request. `ServeRemote` now returns only after the running requests finished.
- Weekly `schema updates` workflow and `scripts/check-schema-updates.sh`: compares the vendored OCA schemas with the published ones (JSON-normalised) and, on a difference, fails and opens or updates an issue. It never commits. Needs the repository variables `V16_SCHEMA_URL`, `V201_SCHEMA_URL`, `V21_SCHEMA_URL`.
- `docs/adr`: architecture decision records with a template and six records of existing decisions (one reader goroutine per connection, message-id correlation, schemas to codegen, schema validation modes, drop-in defaults follow upstream, gateway split).

- `cp.OnAny`: a catch-all handler for CSMS-to-charge-point CALLs with the raw payload, the counterpart of `csms.OnAny`, for simulators and interoperability harnesses.
- Fuzz targets beyond the parser equivalence checks: `FuzzParseRoundTrip` (what `Parse` accepts survives encode and parse), `FuzzValidatorInvariants` (strict/lenient consistency and idempotence), `FuzzTypedDecode` (schema-valid payloads decode into the generated types and re-encode to schema-valid JSON) and `FuzzConnInbound` (arbitrary inbound frames never wedge a connection). A weekly `fuzz` workflow runs them; `make fuzz` runs them locally.
- More fuzz and property targets: `FuzzScanCorruptPrefix` (the prefix scan that answers frames which are not valid JSON reads the same type and id as a JSON decoder), `FuzzPendingModel` and `TestPendingModelRandom` (a model-based test of the outbound call table and call slot: random interleavings of sync and async CALLs, CALLRESULT, CALLERROR, stray answers, cancellation, timeouts and close, in serialized and concurrent mode, under `testing/synctest`), and `FuzzIDTokenStatuses` / `FuzzVersions` (the `gocpp-csms serve` list flags parse to valid values and round-trip through `String`). All run in the weekly `fuzz` workflow and `make fuzz`.
- `internal/hostile`: hostile-peer tests against a live CSMS (slowloris, oversized and fragmented frames, invalid UTF-8, ping flood, half-open and reset connections, interleaved garbage), asserting that other charge points are still served and that no goroutine leaks.
- `interop/loadtest` and `interop/parity`: the large-fleet load and soak harness (separate Go modules, not part of the root module) and the three parity CSMS binaries it drives (gocpp, the `compat/ocppgo` drop-in and upstream ocpp-go v0.19.0). See `interop/loadtest/README.md`.
- `cmd/gocpp-csms`: a standalone test CSMS for OCPP 1.6, 2.0.1 and 2.1 in the root
  module (`go install github.com/shiv3/gocpp/cmd/gocpp-csms@latest`), ported from the
  ocpp-cp-simulator e2e suite with its behaviour unchanged. `--version X` runs one
  version on ephemeral loopback ports, announces them on stdout
  (`E2E_CSMS_PORTS {"ocpp":N,"http":N}`), records every handled charge point CALL as an
  NDJSON line, and serves `/healthz`, `/command`, `/behavior` and `/sequence` for
  CSMS-initiated commands, boot sequences, authorization policies, offline simulation
  and timed command sequences. A contract test pins the stdout format, the control
  envelopes and the default answers. Shipped in the release archives. See
  `docs/gocpp-csms.md`.
- `gocpp-csms serve`: a configurable serve mode next to the frozen `--version` mode.
  One listener serves OCPP 1.6, 2.0.1 and 2.1 (subprotocol negotiation) under a
  configurable path prefix (charge point id = last path segment); flags with
  `GOCPP_CSMS_*` environment defaults; TLS, mTLS (optionally binding the certificate
  common name to the charge point id) and HTTP Basic Auth from a static file (clear or
  bcrypt passwords); JSON or text logs with a level; `/healthz`, `/readyz` and
  Prometheus `/metrics`; a drain on SIGTERM; a connection limit. Every
  charge-point-initiated action of each version gets a schema-valid accepting answer
  (security, firmware, diagnostics and log status, the 2.x Notify* family,
  ReportChargingProfiles, ...), with real transaction tracking (1.6 transaction ids,
  2.x `transactionInfo`, `idTokenInfo`) readable on `GET /transactions`.
  `POST /command` sends any CSMS-initiated action of the charge point's version with a
  raw JSON payload validated against the schema first; `GET /connections` lists the
  connected charge points. `--record` writes the legacy NDJSON frame lines on stdout.
  The binary is split into internal packages with documented extension points for
  later features (see "Architecture" in `docs/gocpp-csms.md`).
- `gocpp-csms serve`: the opt-in controller profile (`--controller*` flags): a state
  model of charge points and connectors (boot data, status and error code with timestamp
  ordering, last measurements per measurand and phase, running transaction, reboot
  handling) for OCPP 1.6 and 2.x on `GET /chargepoints[/{id}]`; a setup sequence after
  an Accepted boot (availability, configuration read, measurand detection, intervals,
  TriggerMessage) and a meter watchdog; `POST/DELETE /chargepoints/{id}/limit` and
  `GET /chargepoints/{id}/schedule` for single-period charging profiles; a remote-start
  policy, a boot policy, lenient-parsing toggles and runtime fault injection
  (`PUT /faults`: latency, CALLERROR, ignore). See `docs/gocpp-csms.md`.
- `gocpp-csms serve` hosted test CSMS features, all opt-in: a message log of every
  frame in both directions in wire order (CALL, CALLRESULT, CALLERROR, CSMS-initiated
  calls, unhandled actions) in a ring buffer (`--message-log`, `--message-log-size`)
  served by `GET /messages` (filters `cp`, `action`, `direction`, `since`, `limit`) and
  the SSE stream `GET /messages/stream`, an optional JSONL file
  (`--message-log-file`) and `--record-frames` for wire-order stdout lines; credentials
  sent to charge points are masked. `--hosted` adds open and private instance modes,
  a connection limit answered with HTTP 429 and `Retry-After`, an optional instance
  segment in the URL, and a registry API (`/instance`, `/instance/mode`,
  `/instance/clear`, `/registrations`) issuing a one-time password per
  charge point (stored as a bcrypt hash), persisted atomically to a JSON file
  (`--hosted-state-file`). `--control-token` / `GOCPP_CSMS_CONTROL_TOKEN` protects the
  control API with a bearer token. New extension hooks `WrapOCPP` and `WrapControl`.
  See "Hosted test CSMS" in `docs/gocpp-csms.md`.

- `csms.WithMaxBadFrames(n, window)` / `cp.WithMaxBadFrames` (`dispatcher.Config.MaxBadFrames`,
  `BadFrameWindow`): opt-in. Close a connection with 1008 (policy violation) once the peer has
  sent `n` bad frames within `window`: not valid OCPP-J, unsupported MessageTypeId, a CALL with
  a bad message id, or a CALL rejected by schema validation or undecodable. Off by default.
  Every bad frame is counted by the new optional `observability.BadFrameMetrics`
  (Prometheus `gocpp_bad_frames_total{version,reason}`, OTel `gocpp.bad_frames`), also
  when the limit is off. `dispatcher.InboundOutcome` gains `PeerFault`.
- `csms.WithInboundRateLimit(perSecond, burst)` / `cp.WithInboundRateLimit` and
  `WithInboundRateLimitAction` (`dispatcher.Config.InboundRate`, `InboundBurst`,
  `InboundRateAction`): opt-in per-connection token bucket on inbound CALLs and SENDs.
  Over the limit a CALL is answered with a `GenericError` CALLERROR ("rate limit
  exceeded", `dispatcher.RateLimitReject`, default; `ErrorCodeMapper` sees the new
  `ErrorSourceRateLimit`) and its handler does not run, or the connection is closed
  with 1008 (`dispatcher.RateLimitClose`). Responses are never limited. Counted by the
  new optional `observability.RateLimitMetrics` (Prometheus
  `gocpp_inbound_rate_limited_total{version,outcome}`, OTel `gocpp.inbound_rate_limited`).
  Off by default.
- `ocppj.ErrorCodes(v)` / `ocppj.ValidErrorCode(v, wire)`: the CALLERROR codes each OCPP
  version defines (1.6 `FormationViolation` / `OccurenceConstraintViolation`; 2.x
  `FormatViolation` / `OccurrenceConstraintViolation`, `MessageTypeNotSupported`,
  `RpcFrameworkError`). Opt-in `csms.WithValidateErrorCodes()` / `cp.WithValidateErrorCodes()`
  (`dispatcher.Config.ValidateErrorCodes`): a handler CALLERROR with a code the version does not
  define goes out as `GenericError` (original code kept in the description); an undefined code
  in a received CALLERROR is logged and delivered unchanged. Off by default.
- `csms.WithMaxCPIDLength(n)`, `csms.WithCPIDPattern(re)` and `csms.IdentifierStringPattern`
  (OCPP 2.x identifierString, up to 48 characters): opt-in limits on the charge point id; a
  violating upgrade is refused with HTTP 400 before authentication. Default: any non-empty id
  without "/".
- `cp.HandshakeError` (`cp.AsHandshakeError`): `Connect` now returns it, wrapping the dial
  error with the same message, when the CSMS answered the upgrade with an HTTP status
  (`StatusCode`, `Header` such as Retry-After, `Temporary()`).
- `transport.CloseError` and `transport.AsCloseError(err)`: read the WebSocket close code and
  reason out of the error a connection ends with (for example in `WithOnDisconnect`), with
  `Normal()` (1000, 1001, 1005). `dispatcher.CloseStatus` gains `CloseCode()`.

### Changed

- `schema.ViolationError` has the new fields `Pointer` and `Missing` and the method `Description()` (short CALLERROR text). `Missing` is a slice, so a `ViolationError` value can no longer be compared with `==`; pointers (`*ViolationError`, how it is returned) still can.
- Behaviour change of the native dispatcher with `SerializeOutboundCalls` (the default): when the caller's context of a CALL ends after the CALL was sent, `DoCall` (and `csms`/`cp` `Call`, `DoCallAsync`) still returns the context error at once, but the connection's outstanding-CALL slot now stays taken until the peer answers (the late answer is dropped) or `CallTimeout` elapses, instead of being freed at once. The next queued CALL used to go out on top of the unanswered one, against OCPP-J 1.6 §4.1.1 and OCPP 2.0.1 Part 4 §4.1.1 (a new CALL only once the previous one "has been responded to or has timed out"); a typical trigger was an HTTP client giving up on a command endpoint. A cancelled call that was still waiting for the slot is unchanged (never sent). Without serialization nothing changes.
- Behaviour change (wire output): the typed `csms` and `cp` APIs (`On`, `Call`, `CallAsync`, `OnSend`, `Send`) write every `time.Time` of a generated OCPP 2.0.1 or 2.1 message type in UTC with at most three fractional digits (truncated, never rounded), as OCPP 2.0.1 Part 2 §2.1 (dateTime) requires. Before, `time.Now()` went out as `2026-12-24T01:59:24.910451465+09:00`. Works without a schema registry; only values at `time.Time` positions are touched, the rest of the payload stays byte-identical. OCPP 1.6 types, user types and `CallRaw` payloads are unchanged; inbound parsing is unchanged (nine digits and offsets are still accepted). New `codec.MarshalWire` exposes the same encoding. The gateway's edge Heartbeat answer is truncated to milliseconds as well.
- Behaviour change of the native dispatcher: a data frame that is not valid JSON (for example a truncated `[2,"id","Heartbeat",{`) is now answered instead of only logged. A CALL whose message id can be read from the start of the frame (type 2, string id without escapes, 1 to 36 characters) gets FormationViolation (FormatViolation on 2.x) with that id; on OCPP 2.0.1 and 2.1 any other such frame gets `RpcFrameworkError` with message id `-1`, as OCPP 2.0.1 Part 4 §4.2.3 requires when the message id cannot be read. OCPP 1.6 without a readable CALL id, and any frame that starts as a CALLRESULT, CALLERROR, CALLRESULTERROR or SEND, stay unanswered. The description is fixed text and never quotes the frame. New `dispatcher.ErrorSourceCorruptFrame` lets an `ErrorCodeMapper` change or suppress the `-1` answer. `ParseErrorHook`, bad-frame counting and the `compat/ocppgo` drop-in (`OCPPGoErrorCodeMapper` suppresses both cases) are unchanged.
- `gocpp-csms serve --hosted` private mode: a failed upgrade attempt of a registered charge point cost one bcrypt comparison (about 60 ms of CPU at the default cost) with no bound, so a flood of wrong passwords could take every core, and every reconnect paid it again. At most half the cores (at least one) now run bcrypt comparisons at once, and a reconnect with the password last verified for that registration is checked without bcrypt (a SHA-256 kept in memory, dropped when the password is rotated or the registration deleted). The stored file still holds only the bcrypt hash.
- Behaviour change of the `gocpp-csms serve` binary: an action a charge point cannot send and the connection's OCPP version does not define at all is now answered `NotImplemented` instead of `NotSupported`; an action the version defines but charge points do not send (for example `Reset`) stays `NotSupported`.
- `cp.WithTLSConfig`: the dial used a bare `http.Transport`, without the proxy from the environment and without dial and TLS handshake timeouts, so a server that accepted TCP and never answered the TLS handshake blocked `Run` with no reconnect. It now uses a copy of `http.DefaultTransport` (the transport used without `WithTLSConfig`) with the given TLS configuration.
- Behaviour change of the `gocpp-csms serve` binary: DataTransfer from a charge point is answered `UnknownVendorId` instead of `Accepted` (no vendor is implemented). SignCertificate and the other accept-all answers are unchanged. The legacy fixture mode is unchanged.
- Docs: README and usage.md state that wire schema validation is off by default (a registry alone validates
  nothing) and recommend `WithLenientSchema()` for production, `WithTolerantSchema()` to observe a fleet.
- `gocpp-csms serve` answers Get15118EVCertificate with `Failed` instead of `Accepted`
  with an empty `exiResponse`.
- Behaviour change of the default keepalive (`dispatcher.DefaultConfig`, so `csms.NewServer` and `cp.NewClient` without keepalive options): the WebSocket ping interval is 30 s instead of 54 s. The read idle watchdog (60 s) counts from the last inbound frame, ping or pong, so with a 54 s interval a pong on an idle connection had only 6 s to arrive and a healthy peer with a slower pong was closed although the pong wait is 60 s. It now has 30 s. Pong wait and read timeout are unchanged, so a dead or silent peer is still closed 60 s after its last frame. The `WithOCPPGoCompat` presets keep ocpp-go's timing: the server preset sets its own keepalive, and `cp.WithOCPPGoCompat` now sets the 54 s ping interval of ocpp-go's client explicitly. Set `WithWebSocketPingInterval(54*time.Second)` for the old timing.

### Fixed

- A CALL or SEND whose context had already ended was still written to the peer when no other frame was being sent, and could even return success if the answer arrived first. It now returns the context's error and nothing is sent.
- `gateway.Pool`: `Drain` could return while a request was still running on the drained member. A finishing request that saw zero in flight closed the drain although another request had taken a slot before the drain began. Rare in practice; found by `TestPool_DrainNeverRacesWithPick`.
- Strict schema validation (`schema.Validator.Validate`, the `strict` and `tolerant` modes) reads numbers exactly, as lenient validation already did. It decoded them as float64, so `1.0000000000000000001` or `0.99999999999999999999` passed an `integer` field in strict mode while lenient mode rejected them, and a number beyond the float64 range failed as undecodable instead of being checked against the schema.
- Behaviour change of `gocpp-sim run`: the process exits 1 when any step fails (the CSMS answered a CALLERROR, did not answer in time, or the payload could not be encoded), after printing every step as before and a final `N of M steps failed`. It used to exit 0, so a CI job running a scenario passed against a CSMS that refused or never answered.
- `transport.FakeWS`: `Write` and `Read` after `Close` now always return `ErrFakeClosed`. With room in the send buffer or a queued inbound message, they used to succeed about half the time (Go's `select` picked at random), which could hide or cause flaky results in tests built on the fake.
- `gocppctl rollout run` without `--prometheus` or `--scrape` scraped `http://<admin label>/metrics`, a path the gateway's admin listener does not serve, so every default scrape failed. It now scrapes the lease label `metrics`, which `gocpp-gateway --advertise-metrics host:port` (`GOCPP_GATEWAY_ADVERTISE_METRICS`) publishes; without it the command asks for `--prometheus`, `--scrape` or `--advertise-metrics`.
- `gocpp-csms serve --message-log` / `--message-log-file` / `--record-frames` no longer log credentials in clear: the SetNetworkProfile `connectionData` secrets (2.1 `basicAuthPassword`, `vpn.password`, `vpn.key`, `apn.apnPassword`, `apn.simPin`), the 2.1 NetworkConfiguration secret variables (`VpnPassword`, `VpnKey`, `ApnPassword`, `SimPin`, `BasicAuthPassword`) in SetVariables, GetVariables answers and NotifyReport, the 1.6 `AuthorizationKey` in a GetConfiguration answer, and signed (`<Action>-Signed`) frames of these actions are now masked as `***`.
- `gocpp-gateway --link nats` no longer warns that the link is "neither encrypted nor authenticated" when a client certificate (`--nats-tls-cert`) is given on a `nats://` URL; the certificate turns on TLS and authenticates the gateway, as docs/gateway.md (Security) says.
- `gocpp-csms --hosted-connection-limit`: a charge point that redials while its previous upgrade is still pending no longer gets 429 when that pending upgrade holds the last slot; like a connected id, it replaces its own session without a slot.
- A charge point that offers a subprotocol in another case (`OCPP1.6`) is accepted by the WebSocket library, but its connection ran with the version `"OCPP1.6"` instead of `ocppj.V16`: CALLERRORs used the 2.x spellings, `OnVersion` handlers and schema lookups for 1.6 were skipped. The version mapping now folds case (OCPP-J 1.6 §3.1.2, OCPP 2.0.1 Part 4 §3.1.2), and the clustered pre-claim check matches subprotocols case-insensitively as the accept does. `WithSubProtocols` documents that the server's order decides between several offered versions.
- Schema rejections now answer with a short, single-line CALLERROR
  errorDescription (`schema violation (<keyword>) at "<pointer>"`) instead of
  the validator's full message, which exceeded string[255] and disclosed the
  schema file path. Every encoded errorDescription is bounded to 255 bytes on a
  UTF-8 boundary (OCPP 2.0.1 Part 4 §4.2.3, OCPP-J 1.6 §4.2.3).
  `schema.ViolationError` gains `Pointer`, `Missing` and `Description()`.
- An inbound CALL of an action the connection's OCPP version defines, but with no
  registered handler, is answered `NotSupported` ("recognized but not
  supported") instead of `NotImplemented`, which stays for unknown actions
  (OCPP-J 1.6 §4.2.3, OCPP 2.0.1 Part 4 §4.3 Table 8). New
  `dispatcher.Config.KnownAction`; `csms.NewServer` and `cp.NewClient` set it.
- `cp.Client.Run` no longer panics with a nil pointer dereference when `Close()` runs between the connect and the serve loop (for example from the `WithOnConnect` callback during shutdown); the serve loop uses the connection it just created instead of re-reading the client's current one.
- Dependency bumps for published advisories: go-jose/v4 4.1.4 → 4.1.9 (GO-2026-6810, GO-2026-6812, GO-2026-6813) and golang.org/x/net → 0.64.0 (GO-2026-7052), in every module of the repository that carried an affected version. `core/ocppj/signing` parses with `ParseSignedJSON`, as `ParseSigned` is now deprecated; the package only ever documented and produced the Flattened JSON form, and a compact JWS passed directly to `VerifyPayload` or `UnwrapPayload` is now rejected.
- `addons/router-nats`: `ServeRemote` served the remote calls of an instance one after another (NATS runs a subscription's handler sequentially), so one charge point that was slow to answer delayed every other remote call to that instance by up to the call timeout, and the waiting requesters timed out. Each request now runs in its own goroutine, bounded by the new `WithMaxConcurrentRequests` (default 256); `ServeRemote` waits for the requests in flight before it returns. CI now runs the module's tests.
- Behaviour change of `schema.Validator`: `Validate`, `ValidateLenient` and `ValidateLenientWith` reject a payload with anything but whitespace after its JSON value (`{"a":1} x`, `{}{}`, `{}]`) with a decode error. They used to validate the first value and ignore the rest, so strict mode let invalid JSON from outbound raw payloads (`csms.CallRaw`, `gocpp-csms` `POST /command`) reach the wire inside a frame. Inbound frames are unaffected: `ocppj.Parse` only hands out complete JSON values.
- Typed request/response decoding accepts integral numbers written with a fraction or exponent (`20000.0`, `2e4`) for integer fields, as JSON Schema's `integer` allows. EVerest's libocpp sends such values, and gocpp used to answer them with a TypeConstraintViolation.
- `core/ocppj/signing`: `VerifyPayload` reads the `OCPPMessageTypeId` protected header only when it is an integer. A value such as `2.5` was truncated to 2 and passed a check for CALL; it now matches no expected type.
- `addons/router-temporal`: the delivery activity never heartbeated although the default activity options set a 10 s heartbeat timeout, so a remote call whose charge point took longer than 10 s to answer (the call timeout is 30 s) failed with a heartbeat timeout, and a Temporal server retried the activity, sending the CALL to the charge point again. The activity now heartbeats every third of its heartbeat timeout while the handler runs. CI now runs the module's tests.
- Behaviour change of the dispatcher: an outbound CALL whose message id equals that of a CALL still pending on the same connection (possible with `ocppj.ContextWithOutboundMessageID`, or with an id collision when `SerializeOutboundCalls` is off) now fails before it is sent with the new `ocppj.ErrDuplicateMessageID`. It used to replace the first call's correlation entry, so the first call's timeout and cleanup hit the second call and one of them waited for the full call timeout. Message ids must differ per sender (OCPP-J 1.6 errata §4.1.4, OCPP 2.0.1 Part 4 §4.1.4).
- `addons/link-grpc` and `addons/link-nats`: an envelope kind, `Sent` value or backend role above 255 read from the link no longer wraps around into a defined value (kind 257 was a CALL, `Sent` 257 was `NotSent`, which tells a caller a retry is safe, and kind 260 a session close that is processed while draining). Such values now decode as 255, which no enum defines.
- That integral-number retry decides integrality on the decimal digits instead of a float64 rounding: `1.0000000000000000001`, `0.99999999999999999999` and `1e-400` are no longer decoded into integer fields as 1, 1 and 0, and integral values between 2^53 and the int64 limit written with a fraction or exponent now decode exactly.
- `addons/router-redis`: `CallRemote` ignored the receiver count of `PUBLISH`, so a request to an instance that had stopped (registry binding not yet expired) was lost and the caller waited the whole request timeout (30 s by default) for `context deadline exceeded`. Zero receivers now fail at once with an error wrapping `storage.ErrNotLocal`, as router-nats does for "no responders". CI now runs the module's tests.
- Behaviour change of `schema.Validator`: strict `date-time` validation follows the RFC 3339 section 5.6 grammar, limited to what the generated message types (`time.Time`) decode. It used to accept signed or one-digit time fields (`2026-01-01T+0:00:00Z`) that then failed typed decoding, and a lower-case `t`/`z` or a leap second (`:60`) that `time.Time` cannot read either; such payloads are now refused at validation. Lenient mode still repairs the lower-case forms to `T`/`Z`. Found by the weekly fuzz job (`FuzzTypedDecode`, `FuzzValidatorInvariants`); the failing inputs are in `core/schema/testdata/fuzz`.
- `addons/rollout`: a controller that died after writing the first stage and before storing its state started again from scratch after the restart, took the staged policy for the one in force before the rollout, applied the first stage a second time and, on a later rollback, restored the staged policy instead of the prior one. The revision to roll back to is now stored before the first write; the resumed controller recognises its own first stage and waits for the gateways, or yields when someone else changed the policy.
- `csms.Server.ListenAndServe` now reads request headers for at most 10 seconds per connection (it used `http.ListenAndServe`, which has no timeout), so a peer that never finishes its HTTP request no longer holds a socket and goroutine forever.
- `gocpp-csms serve`: the transaction store kept every active transaction for ever (a charge point that never sends StopTransaction or `Ended`, or sends events with fresh transaction ids, grew it without bound) and scanned all of them on every 1.6 StartTransaction. New `--max-active-transactions` (`GOCPP_CSMS_MAX_ACTIVE_TRANSACTIONS`, default 100000, 0 = unlimited): beyond it the least recently updated active transaction is ended with `stoppedReason` `Evicted` and kept among the ended ones. StartTransaction now finds the transaction to replace through a per-connector index.
- `gocpp-csms serve`: a TransactionEvent for a transaction that had already ended (a retried `Ended` whose answer was lost, 2.0.1 Part 2 E13, or an `Updated` delivered after the `Ended`) created it again: a second ended entry, or an active transaction that never ends. Such events now change nothing and are answered from the ended transaction; a transaction the store evicted comes back with its next event.

## [0.4.0] - 2026-11-25

Compat module: the next drop-in tag is `compat/ocppgo/v0.19.0-gocpp.3`. It contains
OCPP 2.0.1/1.6 type changes that follow the OCA schemas and are **breaking for
callers of those types** — see "Fixed (compat/ocppgo, breaking…)" below and the compat
README.

### Changed

- compat/ocppgo dependencies: logrus 1.9.3 (PR #323), universal-translator 0.18.1 and
  locales 0.14.1 (PR #324), validator.v9 9.31.0, go-jose 4.1.9, jsonschema 6.0.3.
- The generated `RegisterCSMS` of each version (`v16/handlers`, `v201/handlers`,
  `v21/handlers`) now registers for that version only (via `csms.OnVersion`), so the
  registrars of several versions no longer overwrite each other on a shared server. A
  charge point of another version than the one registered now gets NotImplemented
  instead of reaching the wrong-version handler.

### Added

- `csms.Conn.ClientIP()`, `csms.ClientIP()` and `csms.WithTrustedProxies(prefixes...)`:
  the charge point's address behind reverse proxies, from the rightmost
  `X-Forwarded-For` hop that is not a trusted proxy (or `X-Real-IP`). Without the option
  `ClientIP()` is the host of `RemoteAddr` and the headers are never believed.
- compat/ocppgo: `compat.SetValidationErrorToCallback(endpoint, true)` (opt-in): an
  answer that fails parsing or validation completes the request's callback at
  once instead of at the call timeout (ocpp-go issues #175, #234).
- `compat/ocppgo`: opt-in `compat.Leniency` flags for real-charger quirks, per server,
  default unchanged: `AllowEmptyConfigurationValue` (also for the ChangeConfiguration
  request the server sends), `AllowEmptyIdTag` (Authorize, StartTransaction; sent
  RemoteStartTransaction), `AllowEmptySampledValueValue`, `AllowVendorMeasurands`
  (measurand and unit), `AllowNumericSampledValue`, `PreserveLargeIntegers` (payload
  numbers decoded with `json.Number`, so a transactionId of 9223372036854775807 survives)
  and `LenientDateTime`.
- `compat/ocppgo`: opt-in server helpers in package `compat`, defaults unchanged:
  `ConnectionIDs`, `Handler` + `StartWithoutListener` (mount the websocket handler on
  an external mux or router), `SetBasicAuthIDHandler` (basic auth that sees the charge
  point id), `SetIDResolver` (id from a nested path), `SetCompression` (permessage-deflate)
  and `SetConnTimeouts` (call and idle timeout per connection).
- `csms.OnVersion` / `csms.OnSendVersion` and `dispatcher.HandlerRegistry.RegisterVersion`:
  a handler registry keyed by (version, action), so one `csms.Server` can serve 1.6,
  2.0.1 and 2.1 charge points with same-named actions. `csms.On` is unchanged and
  stays the version-agnostic default.
- `csms.AfterReply(ctx, fn)` / `dispatcher.AfterReply`: run `fn` after the handler's
  CALLRESULT has been written (e.g. BootNotification → GetConfiguration; ocpp-go issues
  #184, #189). Ordering guarantees are documented in `docs/ordering.md`. Costs two
  allocations (+96 B) per inbound CALL.
- Lenient-mode extras, all opt-in and only effective with `WithLenientSchema`:
  `WithLenientEmptyNumbers()` (`""` in a numeric field reads as 0; ocpp-go issue #190),
  `WithLenientDefaultMissing(prop, value)` / `WithLenientMissingChargingRateUnit()`,
  `WithLenientUnknownEnumValues(props...)` / `WithLenientVendorMeasurands()`.
- compat/ocppgo: "bridge mode" (application wraps `ws.WsServer`) is documented; the
  module `retract`s `v0.17.2-gocpp.1`, which is unmaintained.

### Fixed

- compat/ocppgo: `ocppj.SetLogger`, `ws.SetLogger`, `ocppj.SetMessageValidation`,
  `ocppj.SetHTMLEscape` and `ocppj.SetMessageIdGenerator` are race free (safe while
  endpoints run; ocpp-go issues #231, #309, PRs #391, ocpp-go fork commits f389d7c8,
  fdfd08fc). `ParseMessage` returns an `InternalError` instead of dereferencing a nil
  profile for a pending request of an unsupported feature (PR #413, 2bd568b7).
  The exported variable `ocppj.EscapeHTML` is unchanged (API); `SetHTMLEscape` takes
  precedence once called.
- compat/ocppgo client (ocpp-go's code, on by default because these are panic and hang
  fixes; ocpp-go issues #143, #153, #205, PRs #91, and the evcc/grid-x/enesismail fork
  fixes): `Stop` is idempotent and safe before `Start` and during a reconnect (no
  `close of closed channel`, no connection left behind); `SendRequest` during or after
  `Stop` returns an error instead of hanging or panicking; no `send on closed channel`
  in `ws.Client.Write`; `DefaultClientDispatcher.Pause`/doorbell sends cannot deadlock;
  panics in application handlers, callbacks and the `ocppj` message handlers are
  recovered (the request is answered with `InternalError`, reported on `Errors()`);
  inbound requests after `Stop` are ignored; 2.0.1 `ChargingStation.Stop` closes its
  stop channel and drops pending callbacks; `ws.Client` handlers and error channel are
  synchronised (`TestClientErrors` is race clean, the `-race` skip in CI is gone).
- compat/ocppgo: the callbacks of requests pending at a disconnect are now failed
  (`client disconnected, no response received from client`) even when the
  application registered no disconnect handler. Before, the callback of a call
  made before the drop received the first response after the charge point
  reconnected (ocpp-go issues #67, #294, #306, #363, PR #406, #432).

### Fixed (compat/ocppgo, breaking for callers of these types)

- compat/ocppgo OCPP 2.0.1 smart charging types follow the OCA schema where upstream
  v0.19.0 does not: `smartcharging.CompositeSchedule` is the flat schema shape
  (`ChargingSchedulePeriod`, `EvseID`, `Duration`, `ScheduleStart`, `ChargingRateUnit`;
  `StartDateTime`/`ChargingSchedule` removed), `GetCompositeScheduleResponse.EvseID` is
  removed (it is `Schedule.EvseID`) and `StatusInfo` added, `NewGetCompositeScheduleResponse`
  takes only the status, `types.ChargingSchedulePeriod.PhaseToUse` added (upstream
  #355, #385, #386, #418). The reviewed deviations are listed in
  `compat/ocppgo/scripts/apidiff-allow.txt`; migration notes in the compat README,
  "Breaking changes vs upstream v0.19.0 (schema conformance)".
- compat/ocppgo OCPP 2.0.1, breaking for callers of these types: `GetCertificateStatusResponse.Status`
  is `types.Certificate15118EVStatus` (`Accepted`/`Failed`; upstream #429, #381);
  `types.IdTokenInfo.EvseID` added (struct no longer comparable); `GetVariableResult` gains
  `AttributeStatusInfo` and accepts `attributeValue` up to 2500; `OCSPRequestDataType.ResponderURL`
  is required; `LogStatusNotification` accepts `AcceptedCanceled` (#426); an empty
  `NotifyCustomerInformation.data` is valid (#425, #428); `GetLogResponse.filename` is limited to
  255 (#424); `GetInstalledCertificateIdsRequest` no longer sends `"certificateType":null` (#427);
  all per the OCA schemas.
- compat/ocppgo OCPP 2.0.1: every request, response and nested struct has
  `CustomData *types.CustomData` (`vendorId` plus arbitrary vendor properties, kept in `Extra`;
  upstream #365, #384); breaking for callers using unkeyed struct literals of these types.
- compat/ocppgo OCPP 1.6, breaking for callers of these types: `types.ChargingProfile.TransactionId`
  is `*int` (upstream #350); `GetLogResponse.Filename` is limited to 255 (#424); certificate hash
  validation no longer panics in programs that import only OCPP 1.6 packages.

## [0.3.3] - 2026-11-24

### Changed (behaviour change in compat mode)

- `csms.WithOCPPGoCompat()` / `cp.WithOCPPGoCompat()` validate like ocpp-go
  (`WithOCPPGoValidation()` instead of `WithLenientSchema()`: wrong types, enum case,
  out-of-range values and malformed timestamps are rejected, a zone-less timestamp,
  unknown properties and structured `data` are accepted); `csms` also sets
  `WithKeepAcceptingAfterShutdown()` (`Shutdown` closes the current connections,
  upgrades stay accepted). `WithLenientSchema()` / `WithRefuseUpgradesAfterShutdown()`
  after the preset restore the previous behaviour.
- `csms.WithOCPPGoCompat()` now also sets `WithDuplicatePolicy(DuplicatePolicyRejectNewAfterUpgrade)`
  (first wins), `WithUnlimitedMessageSize()` and the new `WithAbruptIdleClose()` (an
  idle connection is dropped without a close frame, as ocpp-go); `cp.WithOCPPGoCompat()`
  also sets `WithUnlimitedMessageSize()`. Put gocpp's behaviour back with options after
  the preset: `WithDuplicatePolicy(DuplicatePolicyCloseExisting)`, `WithMaxMessageSize(n)`,
  `WithGracefulIdleClose()`. Defaults without the preset are unchanged.
- `compat/ocppgo`: the defaults now follow ocpp-go v0.19.0 exactly: duplicate ids are
  first wins (`compat.SetDuplicatePolicy(srv, compat.DuplicateLastWins)` selects gocpp's
  policy; the constants are renumbered, FirstWins is the zero value), an idle connection
  is dropped without a close frame (`compat.SetIdleClose(srv, compat.IdleCloseFrame)`
  sends 1000) and there is no inbound size limit (`compat.SetMaxMessageSize(srv, n)`).
  Panic containment and the per-charger request order are kept.

### Added

- `dispatcher.Config.AnswerInvalidResponse`, `csms.WithAnswerInvalidResponses` / `cp.WithAnswerInvalidResponses` (in the compat presets: an invalid CALLRESULT is answered with a CALLERROR, as ocpp-go).
- `schema.LenientOptions.OCPPGo`, `csms.WithOCPPGoValidation()` / `cp.WithOCPPGoValidation()`, `csms.WithKeepAcceptingAfterShutdown()`.
- `dispatcher.Config.AbortOnReadIdle`, `csms.WithAbruptIdleClose()` / `WithGracefulIdleClose()`.

- `csms.DuplicatePolicyRejectNewAfterUpgrade`: first connection wins and the
  newcomer is upgraded then closed with 1008, as upstream ocpp-go v0.19.0 does.
  `csms.WithUnlimitedMessageSize()` / `cp.WithUnlimitedMessageSize()`: no inbound
  size limit, as ocpp-go v0.19.0. Both are opt-in and not part of
  `WithOCPPGoCompat`.

- `compat/ocppgo`: `compat.SetDuplicatePolicy(srv, compat.DuplicateFirstWins)` reproduces
  upstream ocpp-go v0.19.0's first-wins duplicate id handling; the default stays last wins.

- `compat/ocppgo`: opt-in validation leniency for real chargers, per server, in the
  extra `compat` package: `compat.SetValidationLeniency(endpoint, compat.Leniency{...})`
  (empty `chargePointVendor`, GetConfiguration values over 500 characters, empty
  `sampledValue`, 1.6 spelling `OccurenceConstraintViolation` in CALLERRORs) and the
  generic `compat.SetValidationErrorFilter`. Default behaviour is unchanged
  (upstream ocpp-go v0.19.0); gocpp runtime only.

### Changed

- `WithOCPPGoCompat` (and `dispatcher.OCPPGoErrorCodeMapper`) now target upstream
  ocpp-go v0.19.0 rather than an earlier ocpp-go line: a CALL whose action is not a string
  is answered with FormationViolation instead of being dropped.
  docs/migration-from-ocpp-go.md has the table of defaults, preset and ocpp-go.

- The ocpp-go drop-in targets upstream ocpp-go v0.19.0 only. The module moved
  from `compat/ocppgo-v019` to `compat/ocppgo` (the earlier `v0.17.2` tree is
  removed), so the replace line is now
  `replace github.com/lorenzodonini/ocpp-go => github.com/shiv3/gocpp/compat/ocppgo v0.19.0-gocpp.1`
  (tag `compat/ocppgo/v0.19.0-gocpp.1`, to be created after this change). The CI jobs are `ocppgo-compat`,
  `ocppgo-apidiff` and `ocppgo-license`; the weekly sync follows upstream
  `lorenzodonini/ocpp-go` tags only. The previously published tags
  `compat/ocppgo/v0.17.2-gocpp.1` and `compat/ocppgo-v019/v0.19.0-gocpp.1` stay on
  the Go proxy but are superseded.

## [0.3.2] - 2026-11-23

### Added

- `dispatcher.Config.ParseErrorHook`: lets an embedder see, and optionally
  consume, an inbound frame gocpp could not parse (used by the ocpp-go
  compatibility module to reproduce ocpp-go's envelope errors and
  InvalidMessageHook).
- `dispatcher.Conn.SendCallError`: send a CALLERROR for a message id chosen by the
  embedder (for hooks that answer frames themselves).
- `compat/ocppgo` (Phase 2 and 3): ocpp-go envelope-error and InvalidMessageHook
  parity; admission, drain, metrics and tracing through the `compat` package;
  staged rollout guide (compat/ocppgo/ROLLOUT.md); required-ready CI jobs
  (`ocppgo-compat`, `ocppgo-apidiff`, `ocppgo-license`) and a weekly upstream sync
  workflow (compat/ocppgo/MAINTAINING.md); 1 KB socket buffers per connection.
- `compat/ocppgo-v019`: the same drop-in for upstream ocpp-go v0.19.0.

The compatibility modules are tagged separately:
`compat/ocppgo/v0.17.2-gocpp.1` and `compat/ocppgo-v019/v0.19.0-gocpp.1`.


## [0.3.1] - 2026-11-22

- New nested module `compat/ocppgo`: the public API of an earlier ocpp-go line (`v0.17.2`) on the gocpp runtime (Phase 1: server side). See compat/ocppgo/README.md.

### Added

- `dispatcher.Config.ParseErrorHook` and `dispatcher.Conn.SendCallError`: let an
  embedder take over the answer to a frame gocpp could not parse (used by
  compat/ocppgo for ocpp-go's envelope error texts and InvalidMessageHook).

- `ocppj.ContextWithOutboundMessageID`: send a CALL or SEND with a caller chosen
  message id (for embedders that own the id policy).
- `csms.OnAny`: a public catch-all handler for inbound CALLs without a typed handler.
- `ocppj.CallError.RawDetails`: the errorDetails element as raw JSON, filled for
  a CALLERROR / CALLRESULTERROR received from the peer and honoured when sent
  through `dispatcher.RawCallError`.
- `dispatcher.CloseStatus`, `dispatcher.Conn.AbortWithStatus`,
  `csms.Conn.CloseWithStatus` and `csms.Server.DisconnectWithStatus`: close a
  connection from the server side with a chosen WebSocket close code and reason.

## [0.3.0] - 2026-11-22

### Highlights

- **Gateway mode (Experimental).** Run gocpp as a connection tier
  (`csms.NewGatewayServer`, `cmd/gocpp-gateway`) in front of stateless backends
  (`csms.WithGatewayLink`) over in-process, gRPC (`addons/link-grpc`) or NATS
  (`addons/link-nats`) links. Backends can be redeployed without disconnecting
  chargers. Design: docs/design/gateway.md; guide: docs/gateway.md.
- **Session registry with epoch fencing** (`csms.WithSessionRegistry`,
  `addons/registry-redis`), replacing PutGlobal-style registration for clustered
  servers.
- **Draining and admission control** for every server, embedded or gateway:
  `Server.Drain` (idle-first, paced, close 1012), `WithAcceptRateLimit`, soft
  connection caps and readiness, tenant limits, edge Heartbeat.
- **Staged releases**: routing policies for backend canaries
  (`gateway/routepolicy`, `gocppctl route`), gateway canary tooling
  (`gocppctl gateway`), optional automatic promotion (`addons/rollout`).
- **Observability**: frame/session taps, bounded action labels in metrics,
  session and routing metrics.
- **Performance**: optional adaptive link write linger; handler stack reservation
  that makes embedded dispatch faster than 0.2.0 (see docs/performance.md).

### Upgrade notes

- Embedded single-process servers with default options behave as in 0.2.0.
- Clustered users of `WithInstanceID` keep working through a legacy adapter;
  moving to `WithSessionRegistry` is recommended. `storage.MessageRouter` and the
  router addons are deprecated in favour of the gateway link (removal not before
  v0.4).
- Everything under `gateway/`, the gateway-related csms options, the new storage
  interfaces and the listed dispatcher hooks are **Experimental** and may change
  before v1.0 (see "Stability" in docs/gateway.md).
- Addons and commands are separate modules tagged `addons/<name>/v0.3.0` and
  `cmd/<name>/v0.3.0`.


### Added

- Stability: the public API added for gateway mode is marked experimental ("Experimental:
  this API may change before v1.0." in the doc comments): package `gateway` and its
  subpackages, `csms.NewGatewayServer`, `WithGatewayLink`, `WithSplitInProcess`,
  `WithSplitLink`, `WithRouter`, `WithTenantLimits`, `DrainOptions` and `Server.Drain`,
  `storage.SessionRegistry`/`PolicyStore`/`RouteWriter`, the `core/dispatcher` hooks
  (`Pipeline`, `InboundGate`, `SetAttachment`, `Owner`, `RawCallError`, `WithSentHook`,
  `Quiesce`, `TryDrain`, `ForceDrain`) and the addons `link-grpc`, `link-nats`,
  `registry-redis`, `rollout`. docs/gateway.md and the README list what is stable and
  what is experimental.
- Rollout controller (`addons/rollout`) review fixes: `ConvergeTimeout` is honoured
  (a revision that does not reach every gateway in time is rolled back, and the
  gateway guard and the gates are evaluated while waiting), and the controller state
  (stage, the revision before the rollout, the revision it waits for, timers) is
  persisted in the new optional `storage.StateStore` (memory and `registry-redis`),
  so a restarted `gocppctl rollout run` resumes the same plan and a later rollback
  goes to the right revision. `gocppctl rollout run --fresh` starts over.
- Staged releases, phase 7 chaos leftovers: real-process tests of CSMS calls issued
  from the canary and the stable pool during a canary, the orphan result when the
  calling canary backend dies (gRPC link), a `hold: busy` session during promotion
  and rollback, and a "no NotSent call lost" check in the gateway canary fill.
- Staged releases, phase 7 leftovers: the gateway keeps the pool each session is
  routed to in the registry (`Session.Meta["route.pool"]`, new optional
  `storage.RouteWriter`, implemented by the memory registry and `registry-redis`),
  the gateway exports `gocpp_gateway_late_replies_total{pool}` and
  `gocpp_gateway_orphan_results_total{pool,outcome}` (link-grpc `RoutingMetrics`),
  an orphan result goes to the pool of the calling backend (`CallRequest.CallerPool`),
  and `addons/rollout` has the optional `late_orphan` gates. link-grpc metrics now
  label the default pool `default` instead of an empty string.
- Staged releases, phase 7c (docs/rollout.md part 4): `addons/rollout` (own module),
  the optional, default-off automatic promotion controller: stage plan, gates
  (failed-outcome ratio, CALLERROR code shares, p99 latency, minimum samples, your
  own Prometheus checks), auto-rollback in one revision, yield on manual changes,
  dry-run mode, `PromSource` and `ScrapeSource` (the gateways' own `/metrics`),
  log and Kubernetes event notifiers; `gocppctl rollout validate|run`.
- Staged releases, phase 7b (docs/rollout.md): `gateway/admin` (per-gateway admin
  API: status, paced `shed` by count / min age / attributes, soft cap; client and
  rebalance planner), `gocppctl gateway status|shed|cap|rebalance`,
  `Server.SoftMaxConnections`, `gateway.AttrSource` + `csms.WithAttrSource` +
  `gateway/attrsource` (file and HTTP; keys arrive as `ext.*`), gateway flags
  `--admin-token`, `--advertise-admin`, `--attr-source-*`, `probe --interval` (a
  continuous probe sidecar with `gocpp_probe_*` metrics), manifests with the probe
  sidecar and the admin port, and real-process tests of a gateway canary
  (soft cap, fill, rebalance, kill -9 of the canary, rollback during a shed,
  registry outage during a shed).
- `BenchmarkGatewayIdleFootprint` and `TestGatewayIdleFootprintBounds` (16 KB heap+stack per idle gateway session); `TestIdleFootprintBounds` bounds tightened to 9 KB heap / 6 KB stack so a regression of a few hundred bytes per connection fails. docs/performance.md: "RSS versus live memory".
- Gateway options (phase 6): `csms.WithEdgeHeartbeat` / `WithEdgeResponder` /
  `WithOnEdgeResponse` (a gateway answers Heartbeat, or any configured action,
  itself without a backend hop; opt-in) and `csms.WithTenantLimits` (per-tenant
  session cap checked before the upgrade and a fairly shared per-tenant message
  rate budget; tenant from a request resolver, a cp id mapping or the session
  attributes). `dispatcher.Conn.SetInboundGate`, the optional metrics
  extensions `observability.TenantMetrics` and `EdgeMetrics` (Prometheus and
  OpenTelemetry), `gocpp-gateway --edge-heartbeat --tenant-*` flags, benchmark
  `BenchmarkEdgeAndTenant` and gate `TestGateEdgeAndTenantOverhead`.
- Weighted in-flight caps per tenant (`csms.TenantLimits.InFlightPool`,
  `TenantLimit.Weight` / `MaxInFlight`): the pool is split by weight among the
  tenants with sessions, a tenant is always admitted up to its share and may
  borrow only what other active tenants cannot claim, refusals answer with
  `RejectCode` and count as `kind="inflight"`. `dispatcher.Conn.SetInboundDone`,
  optional `observability.TenantInflightMetrics` (`gocpp_tenant_inflight`),
  `gocpp-gateway --tenant-inflight-pool --tenant-max-inflight --tenant-weights`.
- `storage.MessageRouter`, `csms.WithMessageRouter` and the router addons
  (`router-redis`, `router-nats`, `router-temporal`) are **deprecated** in favour
  of `gateway.Downstream` over a gateway link (design: docs/design/gateway.md).
  Nothing changes at runtime and nothing is removed before v0.4. Migration:
  `csms.RouterDownstream(router)` exposes an existing router as a
  `gateway.Downstream` and `csms.DownstreamRouter(downstream)` exposes a
  `Downstream` to `WithMessageRouter`; docs/clustering.md ("Moving to the gateway
  link") maps each old construct to its replacement. Linters (staticcheck SA1019)
  will flag the deprecated identifiers.
- Frame and session tap exporters (`core/observability/tap`): bounded, lossy,
  never blocking the hot path, with sampling and filters; `tap.JSONL` /
  `JSONLFile` / `Multi` sinks and `linknats.NewTapSink` (NATS subjects per charge
  point); `csms.WithSessionObserver` and `observability.SessionEvent` (opened /
  closed once, on embedded servers and gateways); `gocpp-gateway --tap-*` flags and
  `gocpp_tap_events_total`.
- Conformance and e2e suites in split mode over NATS (`scripts/split-nats-suite.sh`,
  CI job `gateway-modules`): `csms.WithSplitLink` / `csms.SplitLink` (the
  `WithSplitInProcess` topology over any link), `splitmode.Register`
  (`GOCPP_TEST_SPLIT=<name>`), and `addons/link-nats/splitharness`. The main
  module does not depend on `addons/link-nats`.
- Gateway correctness follow-ups: `Backend.Locate` for the gRPC link (`locate`
  capability, `LocateRequest`/`LocateReply` frames), `BackendInfo.Actions` filled
  from the registered handlers and honoured by `PoolSet` (unhandled actions fall
  back to the route's fallback pool and are counted), `csms.WithGatewayAuthCache`
  and `Server.InvalidateAuthCache`, and link protocol skew tests (v1/v2 ranges).
- Staged releases, phase 7a (docs/staged-releases.md): `gateway/routepolicy`
  (declarative routing policy: id / attribute / version / stable-hash percentage
  rules, action rules with a transaction-group lint, `on_unavailable`, `hold: busy`,
  suspend on fallback, error-rate guard; `Engine` implements `gateway.Router` and
  the new `gateway.RouteObserver`), `storage.PolicyStore` (CAS + watch) with memory and
  `addons/registry-redis` implementations, `gateway.PoolReject`, `PoolSet.SetObserver`,
  `linkgrpc.WithRouteObserver`, `inproc.WithRouteObserver`, `cmd/gocppctl`
  (`route validate|show|apply|rollback|status`), gateway flags `--route-policy-file`,
  lease labels `policy_rev` and `suspended`, and the routing metrics
  (`gocpp_gateway_route_*`).

- `addons/link-grpc`: optional adaptive write linger, `WithGatewayWriteLinger(d)` (frames
  to a backend; `gocpp-gateway --link-write-linger`, `GOCPP_GATEWAY_LINK_WRITE_LINGER`) and
  `WithBackendWriteLinger(d)` (frames to a gateway, the replies). Off by default. On a
  stream whose frames follow each other at an average interval of at most d/2, a frame
  that would be written alone waits up to d (at most `MaxWriteLinger`, 5 ms) for the
  frames about to follow and they leave in one write; a stream below that rate writes
  every frame at once and arms no timer, so nothing changes at low rate. The wait ends
  early when a batch is full, and a frame accepted into a wait is never reported as not
  written afterwards (the error attribution of the send queue is unchanged). There is no
  fixed-delay mode: measured, a fixed 100 us added 1.3 ms to the Heartbeat p50 and a
  quarter more CPU at 260 msg/s. Numbers and guidance: docs/gateway.md, "Write linger". `BenchmarkGRPCHopRate`
  (open loop at fixed rates: CPU per message, p50, p99, per linger).
- `dispatcher.Config.DeepHandlerStack`: grow the stack of the goroutine started for an
  inbound message to 16 KB once, before the handler runs. `csms.NewGatewayServer` sets
  it: a gateway's handler is the forward path through the link, about 10 KB deep.

- `addons/link-grpc`: write coalescing on the link stream (frames queued while a write is
  in progress go out together; as one `Batch` message when both ends advertise the new
  `batch` capability, `gateway.CapBatch`; no timer, a lone frame is written at once) and
  `WithStreams(n)` for N Attach streams per gateway. Link protocol stays v1: an older peer
  simply does not negotiate `batch`. Backend request goroutines reserve stack up front.
- Gateway performance gates and benchmarks (`benchmarks/gateway_hop_test.go`,
  `addons/link-grpc/hop_test.go`), pprof on the `gocpp-gateway` admin listener, and the
  measured results in docs/gateway.md.
- `addons/link-grpc` (own module): gRPC link between gateways and backends
  (protobuf contract `gocpp.link.v1`, backends dial gateways, Hello/HelloAck
  protocol and capability negotiation, Drain/DrainAck, Unsupported answers).
- `cmd/gocpp-gateway` (own module): reference gateway binary (`serve`, `probe`),
  Prometheus metrics, `/readyz`, soft session cap, SIGTERM drain; chaos tests with
  real processes; `examples/gke-gateway` manifests.
- Gateway mode (phase 3 of docs/design/gateway.md): `gateway` package (contract:
  `Envelope`, `Upstream`, `Downstream`, `WireError`, `Pool`), `gateway/inproc`
  (in-process link), `csms.NewGatewayServer` (connection tier),
  `csms.WithGatewayLink` + `Server.ServeGateway` / `Server.Upstream` (processing
  tier), `csms.WithGatewayID`, `csms.WithOnOrphanResult`, `Conn.GatewaySession`,
  `csms.WithSplitInProcess`. On a backend `Lookup` returns a session handle whose
  `Call`, `Send` and `Close` go through the link. See docs/gateway.md. The
  conformance and e2e suites run a second time through the in-process link
  (`GOCPP_TEST_SPLIT=1`).
- Staged-release seams: `gateway.BackendInfo`, `DefaultPool`, `PoolSet`,
  `Router` / `RouteInput` / `RouteDecision`, `Envelope.Route`,
  `ControlSetAttrs`, `csms.WithBackendInfo`, `csms.WithRouter`,
  `Conn.UpdateAttrs`. Without a router only the default backend pool gets work.
- `dispatcher.RawCallError`, `dispatcher.WithSentHook`, `HandlerRegistry` send
  fallback (`SetSendFallback`, `ResolveSend`), `ConnMetadata.Owner` /
  `Conn.Owner`.
- `dispatcher.Pipeline` (`NewPipeline`, `RunCall`, `RunSend`, `ValidateInbound`,
  `ValidateOutbound`, `TransformOutbound`, `DecodeSigned`, `MapBuiltinError`): the
  payload policy of a connection (signed-message unwrap, schema validation and
  lenient coercion, outbound transform, handler-error to CALLERROR mapping),
  extracted from `Conn` so it needs only a `Config`, a version and a charge point
  id. Embedded connections use it unchanged; it is the seam a processing tier
  behind a gateway uses to apply identical rules.
- `HandlerRegistry.SetFallback` / `Resolve`: a catch-all handler (receiving the
  action) for actions with no registered handler (`Lookup` is unchanged).
- `transport.StatusServiceRestart` (WebSocket close code 1012).
- `csms.On` / `csms.OnSend` also record the handler in a table typed on
  `*csms.Conn` (internal), used by the upcoming gateway mode.
- `storage.SessionRegistry` (Claim / CAS Release / Reassert with registry-assigned
  epochs, per-gateway lease, `LookupMany`), `memory.NewSessionRegistry`, and
  `csms.WithSessionRegistry` with `csms.SessionConfig`. The server claims a
  session before accepting the WebSocket upgrade, releases it by epoch when the
  connection ends, keeps a gateway lease alive and runs a reconcile loop that
  closes sockets superseded by a newer connection on another instance and
  re-asserts lost records. `csms.Conn.Session()` returns the record.
  `dispatcher.Conn.SetAttachment/Attachment`.
- `addons/registry-redis`: `storage.SessionRegistry` on Redis with Lua scripts.
- `csms.Server.Drain(ctx, DrainOptions)`: moves every charge point off a server
  without a reconnect storm. New upgrades get `503` with a jittered
  `Retry-After` (`Server.Draining`, `Server.ReadyHandler` for readiness), sessions
  are closed at a fixed rate (default sessions / (0.9 x window), window 5 min),
  idle first, with close code 1012 (service restart) and cause
  `ocppj.ErrGatewayDraining`; a busy session stops taking new calls (they fail
  unsent with `ErrGatewayDraining`) and is closed when idle or after its grace;
  at the end of the window the rest are closed with `ocppj.ErrDrainTimeout`.
  `dispatcher.Conn.TryDrain` / `Quiesce` / `ForceDrain` / `Draining` are the
  per-connection primitives.
- Session attributes and gateway labels (aligned with docs/design/gateway.md section 5):
  attributes live in `storage.Session.Meta` under the reserved prefix `attr.`
  (`Session.Attrs()`, `storage.MergeAttrs`; `route.` is reserved for gateway routing
  decisions), `SessionRegistry.SetAttrs` merges (empty value deletes) with a compare
  on the epoch, `Session.GatewayVersion`, `GatewayInfo.Labels` stored in the lease
  (`version`, `policy_rev`, ...; memory and Redis), `csms.SessionConfig.Version/Labels`,
  `Server.SetGatewayLabel`, `csms.WithSessionAttributes`, `Conn.Attrs/SetAttrs`
  (1 KiB cap, `ErrAttrsTooLarge`), `Server.SetSessionAttrs`.
- Targeted drain for rollouts: `DrainOptions.CPIDs/Attrs/Select/Filter/Max/Fraction/
  RefuseDuring` close only the selected sessions (idle first, paced, 1012) while the
  server keeps serving (lease stays `serving`, `ReadyHandler` not-ready meanwhile);
  `Server.DrainStatus` reports progress.
- `csms.WithSoftMaxConnections` / `Server.SetSoftMaxConnections`: `ReadyHandler`
  reports not-ready at or above the soft cap; upgrades and sessions are unaffected.
- `observability.SessionMetrics` (Prometheus and OTel): session duration, closes by
  code and cause, upgrade results.
- `csms.WithAcceptRateLimit(rate, burst)` (token bucket in front of the upgrade,
  `503` + jittered `Retry-After`), `csms.RateLimitListener` (shed connections at TCP
  accept, before TLS), `Server.AdmissionStats`.
- `transport.SharedTicketKeys` / `RotateSharedTicketKeys`: TLS session ticket keys
  derived from a shared secret so a charge point reconnecting to another pod
  resumes its TLS session.
- `observability.SchemaSoftViolationMetrics` (optional extension of `Metrics`).
  The Prometheus (`gocpp_schema_soft_violations_total{version,action,kind,keyword}`)
  and OpenTelemetry (`gocpp.schema_soft_violations`) adapters implement it, and the
  dispatcher's metrics bridge forwards it, so lenient-mode soft violations are now
  exported.

### Changed

- Stack growth on the split path: a gateway's handler goroutines (see
  `DeepHandlerStack` above) and the request goroutines of a `link-grpc` backend now grow
  their stack once, by calling a function with a large frame that returns, instead of
  holding a reserved array in the goroutine's first frame (the callees could not use
  those bytes, so the stack was still copied again further down). Per goroutine that goes
  10 KB deep: 0.66 us instead of 2.6 us (`BenchmarkDeepHandlerStack`).
  The embedded server's handler goroutines keep a small (600-byte) frame reserve at entry:
  removing it made the loopback round trip without schema validation 15% slower than
  before the gateway work (`BenchmarkDispatchRoundTrip` Heartbeat and StatusNotification
  with schema off; the reserve makes both ~22% faster than the 0.2.0 baseline). When
  schema validation runs in the handler path (`SchemaValidate` or `SchemaValidateLenient`
  set, i.e. lenient and strict modes) the stack is pre-grown to 16 KB instead, as on the
  split path: those round trips are 27-71% faster than 0.2.0, where the reserve alone made
  strict Heartbeat 37% slower. Handler goroutines are transient, so the idle footprint is
  unchanged.

- `gocpp-gateway` secure defaults (pre-merge review of the gateway, not yet released): the gRPC link is
  served only with mutual TLS (`--link-tls-cert`, `--link-tls-key`, `--link-client-ca`) unless
  `--link-insecure` is given, which logs a warning; the admin API and pprof moved to their own
  listener `--admin` (default `127.0.0.1:9101`, a non-loopback address needs a token, pprof is behind the
  token, optional `--admin-tls-*`), while `/metrics`, `/healthz` and `/readyz` are on the new
  `--metrics-listen` (default `:9100`); secrets are no longer flags (`--admin-token`, `--redis-password`,
  `--attr-source-token` are replaced by env variables or `--...-file`); Redis TLS
  (`--redis-tls*`) and NATS TLS/credentials options were added. `gocppctl` reads tokens and passwords from
  `GOCPPCTL_ADMIN_TOKEN` / `GOCPPCTL_REDIS_PASSWORD` or `--...-file` flags, has TLS options for the admin API
  and Redis, and the admin client (`gateway/admin.Client`) refuses to send the token over plain HTTP to a
  non-loopback host. `examples/gke-gateway` uses mTLS (cert-manager) and docs/gateway.md has a Security section
  (link, admin, Redis, NATS subject permissions).
- With `WithInstanceID`, the connection registry's global routes are now recorded
  as epoch-ordered sessions when the registry implements `storage.SessionRegistry`
  (the in-memory registries and `InProcessHub` do): a delayed write from an old
  connection can no longer overwrite a newer one, and a superseded socket is
  closed by the reconcile loop. Registries that only implement `ConnectionRegistry`
  keep working through an adapter with their previous guarantees.
- In a clustered server the route is claimed before the WebSocket upgrade is
  accepted (it was published right after), so a slow registry now delays the
  handshake; after `SessionConfig.ClaimTimeout` (2s) the connection is accepted
  unclaimed and claimed in the background.
- `Server.Lookup` reads `SessionRegistry.Lookup`, which honours gateway leases.

### Fixed

- Gateway second-review fixes. Backend: a late `SessionClosed` of an older session no
  longer fires `OnDisconnect` after the newer session's connect when a session registry
  shows the newer session (without a registry apps must ignore a disconnect older than the
  current session's epoch); `Control(Replaced)` is sent only when the new epoch is higher;
  a registry that lost its data and restarted its epochs no longer makes backends skip
  `OnConnect`, and cache reads no longer keep stale sessions from the idle sweep. Server:
  reconcile no longer closes a live socket because of the process's own in-flight claim;
  a failed upgrade no longer restores the own gateway's dead record; `Undrain` and the start
  of `Drain` are atomic. Gateway: a connect decision fetched before
  `InvalidateGatewayAuthCache` is not cached after it; `NotifyPeriodicEventStream` is a
  standard action (checked against the generated profiles); the admin client reuses its
  HTTP transport.
- Metrics: the `action` label of `gocpp_calls_total`, `gocpp_call_duration_seconds`, the
  schema-failure series was the action name the charge
  point sent, so a client inventing names could create unbounded series. Inbound
  actions that are neither a standard OCPP action nor have a registered handler (or an
  edge responder) are now reported as `other`.
- Gateway: the answer to a CSMS call whose caller disappeared is routed to the caller's
  pool, and falls back to the default pool at once when the pool's members vanished
  between the choice and the delivery (it used to be held until the pool wait ran out and
  then dropped). An answer that arrives together with the loss of its caller is reported
  as an orphan result instead of being sent to the dead stream. The
  `orphan_results_total{outcome}` label reflects where the answer went.

- Gateway pre-merge review fixes (session core): a CSMS call whose caller gave up while the frame was written is no longer reported `NotSent` when the charger got it (S1);
  a cancelled `Drain` gives quiesced sessions their calls back, and `Server.Undrain` takes a cancelled full drain back into service (S2); the backend orders sessions
  across gateways by registry epoch (a late `SessionOpened{A,5}` after `{B,6}` is ignored, S3); session events are serialized per charger instead of per 1/64 stripe, so a blocked
  `OnConnect` stalls only its own charger (S4); a reconnect through another gateway closes the old socket at once through `ControlReplaced` sent by the backend (S5); when every member of a
  routed pool refuses a CALL and a fallback pool is usable the message falls back immediately instead of being held for `UpstreamWait` (S6); `Pool.Drain`/`Remove` can no longer lose a race
  with `pick` and hand a request to a drained member (S8); deadlines are not compared across hosts: `Envelope.Deadline-ReceivedAt` and the new `CallRequest.Budget` (link-grpc proto field
  `budget_nanos`) carry relative budgets (S9); `ControlInvalidateAuth` and `Server.InvalidateGatewayAuthCache` invalidate gateway auth caches cluster-wide (S10).
  Also: `HandlerTimeout` starts after signature/schema validation again, the registry-outage connect wait is `ClaimTimeout` once (not twice), `Conn.SetAttrs` no longer races
  the reconcile loop (epoch could go back), the processing tier forgets idle cached sessions, a full gateway refuses before asking the backend to authenticate, and a busy session
  met for the first time under a `hold: busy` rule is held where the previous revision had it.
- Gateway pre-merge fixes, links and registry: `Attempt` stays monotonic when the fallback pool takes over after the
  routed pool's members Nacked; link-grpc sends `Cancel` only to a backend that negotiated the capability, and
  batches are capped at 1 MiB; link-nats bounds its subscriptions' pending queues (no longer unlimited) and treats a
  message over the server's `max_payload` as a permanent error (`linknats.ErrPayloadTooLarge`) instead of "not
  delivered" (no futile redispatch, no "charger not connected"); `registry-redis` policy keys share a hash tag
  (`{policy}`; no CROSSSLOT on Redis Cluster) and `Gateways` reads a lease index set instead of scanning the
  keyspace (key `<prefix>:gwidx`); the frame/session tap keeps session events in a buffer of their own so a frame
  flood cannot drop connects and disconnects.
- Gateway pre-merge fixes: a `RoleCaller` backend sending `Drain` no longer crashes the
  gateway (nil pool member); a write error met while flushing another goroutine's
  frame on a link stream is no longer returned to the goroutine whose own frame was
  written (it caused a redispatch of a delivered CALL); link batches are capped at
  1 MiB; `registry-redis` never hands out an epoch at or below the surviving record's
  when the epoch counter expired or was evicted, and `Reassert` keeps the counter alive.
- Session registry: an upgrade request that fails (missing `Sec-WebSocket-Key`, refused origin, aborted handshake) for a charge point id that is
  connected no longer deletes that connection's route. The pre-check now mirrors `websocket.Accept`, a failure after the claim restores the
  displaced record, and the legacy `ConnectionRegistry` adapter claims only after the upgrade succeeded (review B1 of the gateway integration).
- Gateway backend: a `SessionClosed` that reaches a backend which never saw the session's `SessionOpened` now fires `OnDisconnect` (it was dropped
  as stale with several backends); only a close of a session already replaced by a newer one is suppressed (review B2).
- Per-tenant limits (`WithTenantLimits`): the tenant table no longer keeps one entry
  per tenant id ever seen. Tenants with no session, nothing in flight and a refilled
  message bucket are dropped when the table doubles; metric labels stay bounded by
  `MaxMetricTenants`.
- Gateway admin API: the bearer token is only accepted with the `Bearer ` scheme. Unbounded
  growth from charger-chosen action names in `PoolSet.Unhandled` and the gateway link metrics: names outside
  the standard OCPP set (and not advertised by a backend) are counted as `other`.
- Gateway mode: the processing tier runs the connect/disconnect hooks of one charge point's session events one at a time, so a replaced session's disconnect can no longer run after the new session's connect when `SessionClosed(old)` and `SessionOpened(new)` arrive concurrently. A session event still waiting for a backend when the gateway server closes now gives up after the closing bound instead of keeping a goroutine for the pool's hold time.
- The `ConnectionCount` gauge (`gocpp_connections`) drifted negative when a connection
  was closed twice (a replaced connection is closed by the replacement and by its own
  teardown); the close is now counted once.
- `gocpp_outbound_queue_depth` / `gocpp.outbound_queue.depth` help text and the
  `dispatcher.Conn` doc comment described the removed writer-goroutine queue. The
  metric samples senders waiting for or holding the per-connection write lock
  (1 = uncontended write).

### Docs

- The library default schema mode is off; lenient is opt-in (docs/performance.md
  called it the default; it is only the load-test harness default). README and
  docs/usage.md now say so explicitly.
- WebSocket keepalive is on by default (ping 54s, pong wait 60s, read idle 60s);
  the usage and performance tables said it was disabled.
- `csms.WithMaxConnections` exists (default unlimited); docs/performance.md claimed
  connections cannot be limited.
- `CallTimeout` starts once the call owns the connection's call slot, right before
  the CALL is written, not when `Call` is invoked (the 0.2.0 wording "when the CALL
  is written" was accurate in effect; usage.md is now precise).
- `WithTransactionStore` / `WithConfigStore` are application-facing extension points
  that csms itself does not use.
- README: Go 1.26+ (matches go.mod); 194 messages across 1.6/2.0.1/2.1 (39 + 64 + 91).
- `WithMaxMessageSize` overflow closes with 1009 (covered by `TestMaxMessageSize`).

## [0.2.0] - 2026-11-21

This release collects everything since v0.1.3 (v0.1.4–v0.1.7 were tagged
without changelog sections). It contains breaking changes; pre-v1 minor
versions may break APIs. Read the upgrade notes first.

### Upgrade notes

- **Generated types:** every JSON-Schema `integer` is `int64` (was `int32`);
  JSON-Schema `number` fields are `types.Decimal` (encoded as JSON numbers);
  untyped 2.0.1/2.1 properties such as `DataTransfer.data` are
  `json.RawMessage`; `CustomDataType` keeps unknown properties in `Extra`.
  `datatransfer.Marshal`/`Unmarshal` work on `json.RawMessage`; use
  `MarshalString`/`UnmarshalString` for 1.6.
- **Outbound CALLs are serialized per connection by default** (OCPP-J
  synchronicity). `WithConcurrentCalls()` restores the old, non-compliant
  behaviour.
- **Handler contexts are not cancelled on disconnect**; they carry a per-handler
  deadline (`WithHandlerTimeout`, default 60 s). Use `csms.ConnFromContext(ctx)` /
  `cp.ConnDone(ctx)` to observe a disconnect.
- **Connection model:** one resident goroutine per connection; there is no writer
  goroutine or outbound queue any more, so `WithOutboundQueueSize` is ignored
  (deprecated). Writers take a per-connection write lock in FIFO order.
- **Error codes:** schema/decode rejections use the specific OCPP codes
  (Occurrence/Property/TypeConstraintViolation); unknown message types get
  `MessageTypeNotSupported` on 2.0.1/2.1; types 5/6 are only valid on 2.1.
  `WithOCPPGoCompat()` reproduces ocpp-go's charger-visible behaviour for staged
  migrations (see docs/migration-from-ocpp-go.md).
- **Parsed frames** reference the read buffer (`Frame.Payload`/`ErrData` are
  sub-slices); `NewMsgID` values minted in the same millisecond are unique but not
  ordered.
- **Clustering** is wired: with `WithInstanceID` + a message router, calls reach
  charge points connected to other instances (`Server.Lookup`).

Performance and sizing guidance: docs/performance.md.


### Added
- `docs/performance.md`: runtime guidance (GOMAXPROCS, GOMEMLIMIT, GOGC with measured tradeoffs), schema-mode and handler-pool cost, current per-connection footprint. `docs/architecture.md` and the README describe the one-reader-goroutine connection model.
- `dispatcher.HandlerPool` / `NewHandlerPool(n)` with `Config.HandlerPool`, and
  `csms.WithHandlerPool` / `cp.WithHandlerPool` (off by default): inbound handlers
  run on resident workers with warm stacks when one is idle, and on a new goroutine
  otherwise. It is a non-blocking hand-off, never a queue, so a slow handler cannot
  delay another connection. It removes the stack growth (`runtime.copystack`) of a
  fresh goroutine per message; see docs/performance.md for when it pays.
- `csms.WithOutboundValidation(bool)` / `cp.WithOutboundValidation(bool)` (default
  true): with false, payloads this side produces (handler replies, outbound Calls and
  Sends) skip schema validation and lenient repair; inbound messages are still
  validated as configured. Backed by `dispatcher.Config.SkipOutboundValidation`.
- `BenchmarkDispatchRoundTrip` (benchmarks/, in-memory transport, schema off/lenient/strict)
  and `BenchmarkValidateLenient` / `BenchmarkValidateStrict` (core/schema); baselines in
  docs/performance.md, "Per-message baselines".
- `InboundQueueSize` in `dispatcher.Config` plus `WithInboundQueueSize` and
  `WithOutboundQueueSize` (csms and cp): the reader-to-dispatcher queue is now sized
  independently of the writer queue.
- Footprint benchmarks and guard (`benchmarks/footprint_test.go`):
  `BenchmarkIdleFootprint` (2,000 idle connections, heap/stack/goroutines per
  connection, idle and after one Heartbeat), `BenchmarkHeartbeatMessage[Parallel]`
  (per-message ns/op and allocs/op), and `TestIdleFootprintBounds` asserting upper
  bounds. See docs/performance.md, "Measuring footprint".
- `csms.WithOCPPGoCompat()` / `cp.WithOCPPGoCompat()`: one preset that reproduces
  ocpp-go's charger-visible behaviour for staged migrations (lenient schema,
  ocpp-go error codes, silent drop of bad message ids, UTC whole-second times, no
  server pings with a 60 s idle close). Shorthand for the granular options below;
  later options win. See docs/migration-from-ocpp-go.md for the full table of
  gocpp default vs compat vs ocpp-go.
- `WithErrorCodeMapper(dispatcher.ErrorCodeMapper)` (csms and cp): change the
  CALLERROR code, or suppress the reply, for errors gocpp generates itself;
  `dispatcher.OCPPGoErrorCodeMapper()` mirrors ocpp-go. `ocppj.ProtocolError`
  gains `Elements` and `BadField`; `dispatcher.NewDecodeError` builds the
  decode-failure error typed handlers return.
- `WithMessageIDPolicy` (csms and cp): `MessageIDAuto`, `Accept`, `Reject`, `Drop`
  for an inbound CALL with an empty or over-36-character message id.
- `WithTimeEncoding(schema.TimeEncoding{UTC, Precision})` (csms and cp): control
  how every outbound date-time is written (UTC / fixed fractional digits), guided
  by the schema registry; works on 1.6, 2.0.1 and 2.1. Default unchanged.
- Lenient mode now reads a `null` payload as `{}` (`[2,"id","Heartbeat",null]`)
  and coerces a non-string 1.6 `DataTransfer.data` (object, array, number,
  boolean) to its compact JSON text, as ocpp-go accepts both.
- `csms.WithMaxConnections(n)`: cap simultaneous connections; over the cap the
  upgrade is refused with HTTP 503 + `Retry-After` before the handshake. The
  check-and-reserve is atomic and a same-id reconnect (replacement) is never refused.
- `WithMaxMessageSize(n)` for csms and cp: configurable inbound message size limit
  (default 1 MiB, as before); `transport.NewCoderWSWithLimit`.
- `csms.Conn.Stats()` / `LastActivity()` / `Done()` (`ConnectedAt`, `LastReceivedAt`
  including ping/pong, `LastSentAt`, `PendingCalls`, `QueuedCalls`),
  `csms.Server.Connections()`, `csms.ConnFromContext(ctx)` and `cp.ConnDone(ctx)`.
- `WithHandlerTimeout(d)` for csms and cp (see Changed).
- `WithConcurrentCalls()` for csms and cp: explicit, non-compliant opt-out of call
  serialization.
- Frame observer: `csms.WithFrameObserver` / `cp.WithFrameObserver`
  (`dispatcher.Config.FrameObserver`) receive an `observability.FrameEvent`
  (cp id, version, direction, raw bytes, type, message id, action, time, write
  error) for every inbound frame (including unparsable ones) and every outbound
  frame (after the write attempt; includes signed messages, SEND, CALLERROR and
  CALLRESULTERROR). It runs inline and must be fast; panics are recovered.
  `observability.SlogFrameObserver(logger, level, maxRaw)` is a ready-made logger.
- Message ids: inbound handlers read the frame's id with
  `ocppj.MessageIDFromContext(ctx)`; an outbound `Call`/`CallAsync`/`Send` reports
  the id it was sent with through `ocppj.WithMessageIDCallback(ctx, fn)`, with no
  change to the typed call signatures.
- Optional `observability.ConnectionMetrics` (outbound queue depth, WebSocket
  ping round-trip latency), implemented by the prom (`gocpp_outbound_queue_depth`,
  `gocpp_ping_latency_seconds`) and otel adapters. Existing `Metrics`
  implementations keep working unchanged.
- `cp.WithReconnectBackoff(initial, max, maxElapsed)`: tune the reconnect backoff
  used by `Client.Run`.
- `csms.WithConnConfig` / `csms.ConnTimeouts`: per-charge-point override of call
  timeout, write timeout, ping interval, pong wait and read-idle timeout, evaluated
  at upgrade. Defaults are unchanged.
- Multi-instance routing in `csms`: with `WithInstanceID`, the server registers
  each charge point globally (`PutGlobal`) on connect and removes the route on
  disconnect only if it still names this instance, serves forwarded calls through
  `WithMessageRouter` (`ServeRemote`, stopped by `Shutdown` / `Close`), and the new
  `Server.Lookup(ctx, id)` returns a `*Conn` for a charge point held by another
  instance, so `Call` / `CallRaw` / `CallAsync` are forwarded (`CallRemote`) and
  return the remote typed result, `CallError` and ocppj sentinels transparently.
  New `Conn.Remote()` and `csms.ErrRemoteConn`. See docs/clustering.md.
- `storage.OwnedGlobalDeleter`: optional registry interface for an atomic
  compare-and-delete of a global route (`DeleteGlobalIf`). Registries without it
  get a non-atomic lookup-then-delete.
- `memory.InProcessHub.Registry()`: per-instance registries sharing one global
  route table, for in-process multi-instance tests.
- Lenient schema mode now repairs common charger drift before the typed decode, for
  inbound requests and responses (lorenzodonini/ocpp-go#34, #190, #237, #240, #407):
  near-RFC3339 `date-time` strings (zone-less, space separator, lowercase `t`/`z`,
  `+0900` offsets, any fraction length) are rewritten to RFC3339, and wrong-typed
  primitives (`"1"` for integers, `"32.5"` for numbers, `"true"` for booleans, numbers
  for strings) are converted when lossless. Rewrites are reported as soft violations
  with keywords `format` and `type`. New `csms.WithLenientTimeLocation` /
  `cp.WithLenientTimeLocation` (zone-less default: UTC) and
  `schema.Validator.ValidateLenientWith` / `schema.LenientOptions`. Strict, tolerant
  and off modes are unchanged.
- OCPP 2.x `CustomDataType` keeps unknown properties: the new `Extra
  map[string]json.RawMessage` field round-trips everything beyond `vendorId`
  (the schema leaves it open for vendor extensions). Backed by
  `types.MarshalWithExtra` / `types.UnmarshalWithExtra` in `core/types`. A defined
  field wins over an `Extra` key of the same name on encode.
- `datatransfer.MarshalString` / `datatransfer.UnmarshalString`: the former
  `Marshal` / `Unmarshal` behaviour for the OCPP 1.6 string `data`.
- `csms.Conn.Close(ctx)` and `csms.Server.Disconnect(ctx, id)`: close one charge
  point's connection from the server side (WebSocket close 1000, reason "closed by
  the server"), waiting for teardown up to ctx. The disconnect callback fires once
  with the new cause `ocppj.ErrConnClosedByServer`; pending calls fail with it.
- `schema.ViolationError` (carries the failing JSON-Schema keyword) and
  `dispatcher.SchemaErrorCode` / `dispatcher.DecodeErrorCode`.
- OCPP 2.0.1 / 2.1: a frame with an unknown MessageTypeId and a readable message
  id is answered with CALLERROR `MessageTypeNotSupported` (Part 4 §4.2.3).
  OCPP 1.6J keeps ignoring such frames (the code is not in its error table).
- `csms.Server.Shutdown(ctx)`: gracefully closes live charge-point connections and
  waits for them to drain, up to the ctx deadline (force-closes on timeout).
  `Close()` remains the immediate teardown.
- `csms.WithCheckOrigin(func(*http.Request) bool)`: custom WebSocket origin
  predicate for logic that `WithOriginPatterns` can't express.
- `core/datatransfer` package: generic `Marshal[T]` / `Unmarshal[T]` helpers for
  the free-form `DataTransfer` `Data` payload.
- Generated typed handler interfaces and one-call registrars per version
  (`<version>/handlers`): `CPHandler` / `CSMSHandler` interfaces, embeddable
  `UnimplementedCPHandler` / `UnimplementedCSMSHandler` defaults (return a
  `NotSupported` CallError), and `RegisterCP(*cp.Client, CPHandler)` /
  `RegisterCSMS(*csms.Server, CSMSHandler)`. Replaces the per-message `cp.On` /
  `csms.On` boilerplate with a single call; embed the Unimplemented type to
  implement only the messages you need (gRPC-style). Compile-time type safe.
- Generated typed send helpers per version (`<version>/calls`): `CP<Action>(ctx,
  *cp.Client, req)` for charge-point-sendable messages and `CSMS<Action>(ctx,
  *csms.Conn, req)` for CSMS-sendable messages (DataTransfer gets both). Thin,
  direction-correct, discoverable wrappers over `cp.Call` / `csms.Call`.
- WebSocket origin verification controls for the CSMS: `WithOriginPatterns(...)`
  (cross-origin allowlist) and `WithInsecureSkipVerifyOrigin()` (disable the
  origin check entirely). These map to coder/websocket's `AcceptOptions`. The
  default is unchanged (same-origin verification; requests without an Origin
  header — i.e. non-browser charge points — are always allowed).

### Fixed
- Test hygiene: `TestTimeEncoding_ClientOutbound` closes its client, so `go test -race -count=N ./csms` no longer trips the goroutine-leak check in `TestServerLifecycle*` on later passes.
- Message types 5 (CALLRESULTERROR) and 6 (SEND) are OCPP 2.1 only. On a 1.6 or
  2.0.1 connection they are now treated as unknown message types (2.0.1: CALLERROR
  `MessageTypeNotSupported`; 1.6: ignored, answered under the ocpp-go compat preset)
  instead of resolving a pending call or reaching a SEND handler.
- Flaky `TestCluster_StaleDisconnectKeepsNewerOwner`: the test helper accepted the previous owner's route as proof that the new instance had published. Test-only; docs/clustering.md now states the cross-instance publish-ordering guarantee precisely.
- `csms.CallAsync` / `CallRawAsync` on a local connection called themselves instead of
  the dispatcher (unbounded recursion); they now dispatch the call.
- `cp.Client.Run` no longer stops reconnecting after 15 minutes: the backoff
  library's default `MaxElapsedTime` made `Run` return once a long-lived charge
  point had been up that long and then dropped. It now retries until ctx is
  cancelled (unless `WithReconnectBackoff` sets a finite `maxElapsed`), and the
  schedule restarts from the initial interval after each successful connection.
- **Breaking type change:** JSON Schema `number` fields (for example v1.6
  `ChargingSchedulePeriod.Limit` / `MinChargingRate`, and the v2.0.1/v2.1 `value`,
  `totalCost`, `minChargingRate` fields) are now `types.Decimal`
  (`github.com/shiv3/gocpp/core/types`) instead of `decimal.Decimal`. The old type
  was marshalled as a quoted JSON string unless the application flipped the
  process-global `decimal.MarshalJSONWithoutQuotes`, so gocpp sent numbers as strings
  and its own strict outgoing schema validation rejected them. `types.Decimal` always
  encodes as an unquoted JSON number and decodes both numbers and quoted numeric
  strings; the global is no longer consulted. Migration: replace
  `decimal.NewFromFloat/NewFromInt/NewFromString(...)` with the same-named functions in
  `core/types`, or wrap an existing value with `types.New(d)`; the shopspring methods
  remain available through the embedded value and `d.Shopspring()` returns it.
- `csms.Server` refuses new upgrades with HTTP 503 once `Shutdown` has begun or
  `Close` was called, instead of accepting and immediately closing.
- `csms`: inbound CALL/SEND handling is held until the connection is registered
  (`Get(id)` works) and `OnConnect` has returned; previously a handler could run
  first (flaky `Get` right after the first reply).
- `CallError.WireCode` now spells FormationViolation per version: `FormationViolation`
  on 1.6, `FormatViolation` on 2.0.1/2.1. Handler decode/schema rejections on 2.x
  connections previously used the 1.6 name.
- Generated `validate` struct tags no longer emit `required` on boolean fields.
  go-playground's `required` rejects the zero value, which would have flagged a
  legitimate `false` (e.g. `ConfigurationKey.readonly: false`) for anyone running
  struct-tag validation. (gocpp's own validation is JSON-Schema based and was
  unaffected.)
- Bidirectional `DataTransfer` support. OCPP 1.6/2.0.1/2.1 allow `DataTransfer`
  to be initiated by either peer; a new `ocppj.SentByBoth` direction marks such
  messages, and `CheckDirection` accepts it for any role/op. The generated
  `DataTransfer` profile descriptor (`v16`/`v201`/`v21`) is now `SentByBoth`, so a
  single descriptor works for all of `csms.On`, `csms.Call`, `cp.On`, and
  `cp.Call`. Previously the CSMS-initiated direction (`csms.Call` / `cp.On`)
  returned `ocppj.ErrInvalidDirection`. Backward compatible: existing
  charge-point-initiated usage is unaffected.
- `WithLenientSchema()` (CSMS and CP): a fourth schema-validation mode between
  strict and tolerant. Structurally broken messages (wrong type, missing required)
  are still rejected, but benign non-compliance is logged and passed: unknown/extra
  fields, out-of-bound values (numeric/length/array), and enum case mismatches — the
  last normalized to the canonical value so typed handlers keep matching. Per-keyword
  soft-violation metrics (`SchemaSoftViolation`) surface what real fleets send, for
  data-driven tuning. Avoids dropping transactions when stations send slightly
  non-compliant messages that ocpp-go's looser unmarshal would have accepted.
- A replaced connection (`DuplicatePolicyCloseExisting`) now reports
  `onDisconnect(old, ocppj.ErrConnReplaced)` exactly once and before
  `onConnect(new)`; previously the disconnect arrived after the new connect with
  the generic `ErrConnClosed` cause. The replaced peer gets close code 1008.
- Locally initiated teardown (`Conn.Close`, `Server.Shutdown`, replacement, idle
  watchdog) now sends a WebSocket close frame (1000, or 1008 when replaced)
  instead of dropping the TCP connection (peer saw 1006). `Server.Shutdown`
  closes connections in parallel.
- Panics in `DoCallAsync` callbacks and in the `WithOnConnect` /
  `WithOnDisconnect` hooks are recovered and logged instead of crashing the
  process.
- A CALL with a readable message id but a malformed shape is answered with a
  `FormationViolation` (1.6) / `FormatViolation` (2.x) CallError. CALLRESULT
  accepts extra trailing elements; CALLERROR / CALLRESULTERROR accept a missing
  details element, so pending calls resolve immediately instead of timing out.

### Changed
- The lenient schema path is cheaper: a payload that is `{}` (modulo whitespace) and
  valid for the schema returns without decoding or validating, other payloads are
  decoded by a small reflection-free decoder (strings and numbers share one copy of
  the payload, schema property names and enum values are reused), and the coercion
  walk no longer allocates per element or runs for schemas with nothing coercible.
  Accept/reject decisions, soft findings and normalised output are unchanged
  (differential tests against the previous implementation, plus fuzzing).
- `ocppj.Parse` decodes well-formed frames with a hand-written scanner (2 allocations
  for a CALL instead of 11) and falls back to the previous reflective decoder for
  anything unusual, so frames and errors are identical (`FuzzParseEquivalence`).
  `Frame.Payload` and `Frame.ErrData` are now sub-slices of the input buffer instead
  of copies: do not modify the buffer passed to `Parse` while the Frame is in use.
  The `Encode*` functions build the frame in one allocation.
- `ocppj.NewMsgID` no longer takes a process-wide mutex (math/rand/v2 instead of a
  crypto/rand monotonic source). Ids stay unique and time-sortable, but two ids from
  the same millisecond are no longer ordered by creation.
- The read idle watchdog and the WebSocket ping loop are `time.AfterFunc` timers
  instead of two goroutines per connection (8 -> 6 resident goroutines, ~2 KB less
  stack and ~1.8 KB less heap per connection), and inbound frames no longer
  signal a channel (two atomic stores). The idle deadline is measured on the
  monotonic clock. Behaviour is unchanged, except that the ping interval now
  counts from the end of the previous ping instead of a fixed ticker.
- Connection teardown is one `context.AfterFunc` callback instead of a closer
  goroutine plus a goroutine that waited for the others (6 -> 4 resident
  goroutines per server-side connection, ~6 KB less stack). Behaviour is unchanged:
  the same close frame per cause, `Close` still returns only after everything of the
  connection has stopped. `Conn.StartKeepalive` is now tracked like async calls
  (call it after `Start`; on a connection that is already closing it does nothing).
- `csms`: the HTTP handler that accepted a WebSocket upgrade returns right after
  the connection is registered, and the disconnect cleanup (disconnect callback,
  `Close`, registry removal) runs from a `context.AfterFunc`. A server-side
  connection holds 3 goroutines instead of 4 and no longer keeps the upgrade
  `*http.Request` alive (about 8 KB of stack and 3.5 KB of heap less per
  connection). Callback order is unchanged.
- No dispatcher goroutine per connection: the reader starts a handler goroutine
  itself when a slot is free, and parks further CALLs/SENDs in a bounded queue
  (`InboundQueueSize`, allocated only while frames wait) that finishing handlers
  drain. A server-side connection holds 2 goroutines (reader, writer) and about
  4 KB less stack and 0.8 KB less heap. Ordering and limits are unchanged
  (arrival-order starts, at most `MaxConcurrentHandlers` per connection,
  `HoldInbound` holds CALL/SEND only), and the reader still only stops when the
  queue is full. Differences: a handler waiting for `GlobalHandlerLimiter` now
  waits on its own goroutine (at most `MaxConcurrentHandlers` of them per
  connection) rather than on the dispatcher, and the queue now holds
  `InboundQueueSize` frames in total (it used to hold that many plus one in the
  dispatcher). `Conn` gains no public API; the reader body is split out as
  `handleMessage`, the entry point a push-style transport can drive.
- No writer goroutine per connection: whoever produced a frame (a handler, a
  caller of `DoCall`/`DoSend`, the reader for protocol-error replies) writes it
  under a per-connection write lock (a capacity-1 channel, FIFO, with
  context-aware waiting). A server-side connection now holds exactly one
  resident goroutine (the reader), about 2 KB less stack and 0.8 KB less heap, and a frame no
  longer crosses two goroutine handoffs. Behaviour changes to be aware of:
  1. A sender that already holds the write lock is not released by connection
     cancel until its write returns, which is bounded by `WriteTimeout` or by
     the transport closing during teardown (before, `send` returned as soon as the
     connection context ended). Senders still waiting for the lock leave
     immediately on their own context or the connection's.
  2. The `OutboundQueueDepth` metric now samples the number of senders waiting
     for or holding the write lock (1 = uncontended), not the length of a queue.
  3. `OutboundQueueSize`, `WithOutboundQueueSize` (csms, cp) have no effect any
     more and are deprecated; remove them.
  4. The frame observer's outbound calls run on the sending goroutine while it
     holds the write lock (still in wire order); an observer must not send on the
     same connection synchronously (it could not before either), and a slow
     observer delays that connection's writes only.
  Also: protocol-error replies from the reader are sent from at most 4 tracked
  background goroutines per connection and dropped beyond that (before: dropped
  when the 4-slot queue was full). `transport.WS` documents that `Ping` and
  `Close` may run concurrently with `Write`, that `Write` calls are serialized
  by the dispatcher, and that the slice returned by `Read` belongs to the caller.
- Dispatcher allocation diet (per message and per connection): the inbound
  handler context is built from one per-connection base plus the message id (and
  the `HandlerTimeout` deadline) instead of five nested contexts; the outbound
  call timeout is one `time.AfterFunc` instead of a context plus a context
  callback; the write timeout of a transport that implements the new optional
  `transport.Aborter` (the built-in coder transport and `FakeWS` do) is one lazily
  armed timer per connection instead of a context per write (other transports
  keep a per-write context); trace span attributes are set only for recording
  spans. Observable differences: a `DoCall` whose own context ends first now
  always returns that context's error (before, it could randomly return
  `ErrCallTimeout`), and a write that exceeds `WriteTimeout` aborts the socket
  without a close frame, as before. `transport.StatusAbnormalClosure` (1006) is
  added.
- Small per-connection savings (about 0.3 KB heap each): `dispatcher.NewConnShared`
  takes a `*Config` shared by many connections, and `csms` builds one config per
  negotiated version instead of copying it for every connection (a server with
  `WithConnConfig` still builds one per connection); the pending-call table keeps
  its first entry inline and allocates a map only for a second concurrent call.
- Socket buffers per connection shrink from net/http's 4 KB + 4 KB to 1 KB + 1 KB
  (about 6 KB less heap per connection, 14.0 -> 8.2 KB), via a `Hijack` wrapper
  around the ResponseWriter handed to the WebSocket library. New
  `csms.WithIOBufferSizes(read, write)` changes it (0 keeps net/http's 4096 for
  that side). Frames larger than the buffer bypass it; a frame over the write
  buffer size costs one extra write syscall. Bytes the client sends in the same
  segment as the handshake are preserved.
- Per-connection queue defaults shrink: `OutboundQueueSize` 64 -> 4 and the new
  `InboundQueueSize` defaults to 4 (the inbound queue used to share
  `OutboundQueueSize`). Idle heap per connection drops from ~34 KB to ~23 KB.
  The inbound queue only fills while all `MaxConcurrentHandlers` slots are busy,
  and then stops the reader (CALLRESULTs included); handlers that block for long
  on one connection may want `WithInboundQueueSize` raised. Migration: set the
  two options to 64 to restore the old depths.
- Strict schema mode now enforces the OCPP-J 36-character message id limit on
  inbound CALLs: an over-long id is answered with CALLERROR FormationViolation
  (FormatViolation on 2.x, id echoed) and an empty id is dropped. Lenient and
  tolerant modes accept both and log a warning. Restore the old behaviour with
  `WithMessageIDPolicy(dispatcher.MessageIDAccept)`.
- **Behaviour change: outbound CALLs are serialized by default** (OCPP 1.6J §4.1.1,
  2.0.1 Part 4 §4.1: no new CALL while one is outstanding), on csms and cp, all
  versions. Calls wait in one bounded per-connection FIFO shared by `Call` and
  `CallAsync` (`WithAsyncQueueSize`, default 64; beyond it `ocppj.ErrQueueFull`);
  `CallTimeout` starts when the CALL is written; a call cancelled while queued is
  never sent; replies and SEND bypass the queue; connections do not affect each
  other. Migration: code that relied on several in-flight Calls per charger now sees
  them sent one after another (latency adds up; a slow charger delays its own later
  calls, not other chargers'). `WithSerializedCalls()` is now the default and a
  no-op; `WithConcurrentCalls()` restores the old behaviour. `dispatcher.DefaultConfig()`
  now sets `SerializeOutboundCalls: true`.
- **Behaviour change: inbound handler contexts are no longer cancelled when the
  connection drops.** They keep the connection context's values but are cancelled only
  by a per-handler deadline (`WithHandlerTimeout`, default 60s, `0` = none). A handler
  that exceeds it and returns the context error is answered with `InternalError`; the
  CALLRESULT of a handler finishing after a disconnect is dropped silently. Migration:
  handlers that relied on `ctx.Done()` to notice a disconnect must select on
  `csms.ConnFromContext(ctx)` -> `Done()` (CSMS) or `cp.ConnDone(ctx)` (charge point).

- `memory.NewConnectionRegistry` now stores global routes (`PutGlobal` /
  `LookupGlobal` / `DeleteGlobal` were no-ops). Code relying on `LookupGlobal`
  always reporting not-found must not rely on it any more.
- **Breaking (generated types):** every OCPP JSON-Schema `integer` is now `int64`
  (was `int32`) in v16, v201 and v21, so vendor values such as a 1.6
  `transactionId` of 9223372036854775807 decode instead of overflowing
  (lorenzodonini/ocpp-go#188). Migration: change `int32` variables, pointers and
  slices that feed message fields to `int64` (`*int32` -> `*int64`, `[]int32` ->
  `[]int64`).
- **Breaking (OCPP 2.0.1 / 2.1):** `DataTransferRequest.Data` and
  `DataTransferResponse.Data` are `json.RawMessage` (was `*string`). The OCA
  schemas declare `data` without a type, so any JSON value is valid on the wire;
  a JSON object used to pass schema validation and then fail typed decoding
  (lorenzodonini/ocpp-go#257). Generally, any schema property with no `type` is
  now generated as `json.RawMessage`; DataTransfer `data` is the only one in the
  v201 and v21 schemas. OCPP 1.6 keeps `*string` (its schema says string).
  Migration: wrap the payload in `json.RawMessage` (or call `datatransfer.Marshal`);
  read it with `datatransfer.Unmarshal` or `json.Unmarshal`. A plain string must now be
  a JSON string literal (quotes included).
- **Breaking:** `datatransfer.Marshal` returns `json.RawMessage` and
  `datatransfer.Unmarshal` takes `json.RawMessage` (OCPP 2.x). For OCPP 1.6 use
  `MarshalString` / `UnmarshalString`.
- `CustomDataType` (2.x) now has custom `MarshalJSON` / `UnmarshalJSON` and an
  `Extra` field (lorenzodonini/ocpp-go#384); composite literals using field names
  are unaffected.
- Behaviour change: schema rejections of inbound CALLs are no longer always
  `FormationViolation` / `FormatViolation`. The first violated keyword selects the
  code: missing required fields / occurrence limits -> `OccurenceConstraintViolation`
  (1.6 wire spelling) / `OccurrenceConstraintViolation`; enum, length, range,
  pattern, format -> `PropertyConstraintViolation`; wrong JSON type of a property
  (also typed-decode failures in `csms.On` / `cp.On`) -> `TypeConstraintViolation`.
  A payload that is not an object stays `FormationViolation` / `FormatViolation`.

## [0.1.3] - 2026-06-16

### Added
- Callback-style async calls: `csms.CallAsync` / `cp.CallAsync` (plus untyped
  `CallRawAsync`) send a request without blocking and deliver the typed response (or
  error) to a callback. With `WithSerializedCalls` they're queued on a per-connection
  FIFO and sent one outstanding at a time (callback in submission order); otherwise
  they run concurrently. Queue bound via `WithAsyncQueueSize` (default 64;
  `ocppj.ErrQueueFull` when full). Eases migration from ocpp-go's `SendRequestAsync`.

## [0.1.2] - 2026-06-16

All additions are opt-in and preserve prior default behavior.

### Added
- WebSocket ping/pong keepalive on both endpoints (`WithWebSocketPingInterval` +
  `WithWebSocketPongWait`); a missed pong tears down dead peers.
- Charge-point auto-Heartbeat via `cp.WithHeartbeatInterval`.
- Charge-point client authentication and transport options: `cp.WithBasicAuth`,
  `cp.WithHTTPHeader`, `cp.WithTLSConfig` (OCPP Security Profiles 1/2/3).
- `WithSerializedCalls()` (CSMS and CP): cap outbound CALLs to one outstanding per
  connection.
- `cp.WithOfflineQueue(capacity)`: bounded FIFO queue for CP-originated calls while
  disconnected, flushed FIFO on reconnect (`ocppj.ErrQueueFull` at capacity). In-flight
  CALLs fail with `ocppj.ErrConnClosed` on disconnect by default; `cp.WithRetryInFlightCalls()`
  opts into resend after reconnect.
- Connection lifecycle callbacks: `cp.WithOnConnect`/`WithOnDisconnect`/`WithOnReconnect`
  and `csms.WithOnConnect`/`WithOnDisconnect`.
- Schema validation extended to outbound requests, inbound responses, and handler
  responses (previously inbound requests only).

### Changed
- Behaviour change: schema rejections of inbound CALLs are no longer always
  `FormationViolation` / `FormatViolation`. The first violated keyword selects the
  code: missing required fields / occurrence limits -> `OccurenceConstraintViolation`
  (1.6 wire spelling) / `OccurrenceConstraintViolation`; enum, length, range,
  pattern, format -> `PropertyConstraintViolation`; wrong JSON type of a property
  (also typed-decode failures in `csms.On` / `cp.On`) -> `TypeConstraintViolation`.
  A payload that is not an object stays `FormationViolation` / `FormatViolation`.
- **BREAKING:** remove `csms.WithHeartbeatInterval` — in OCPP the Charge Point emits
  Heartbeat, never the CSMS. Use `cp.WithHeartbeatInterval`.

## [0.1.1] - 2026-06-16

### Changed
- **BREAKING:** rename the OCPP error-code constant `ErrorCodeRpcFrameworkError` to
  `ErrorCodeRPCFrameworkError` (Go naming; the on-the-wire value `"RpcFrameworkError"`
  is unchanged).
- Adopt golangci-lint v2 (built with the current Go toolchain so it lints a `go 1.26`
  module) and resolve all findings.

## [0.1.0] - 2026-06-16

### Added
- OCPP 1.6 (incl. Security Extensions), 2.0.1, and 2.1 message support from a single
  module — generated from the official OCA JSON schemas.
- Generics-first CSMS and Charge Point APIs (`csms.On`/`csms.Call`, `cp.On`/`cp.Call`)
  with compile-time direction enforcement.
- Context-driven dispatcher: one writer goroutine, context-bound lifecycle, panic-safe
  handlers, race- and goroutine-leak-tested.
- JSON-Schema-driven codegen with embedded runtime validation and a merge-patch override
  mechanism; deterministic output.
- Two-layer validation: JSON Schema (strict mode) + generated `validate` struct tags.
- Pluggable Storage (ConnectionRegistry, MessageRouter, TransactionStore, ConfigStore),
  Auth (None/BasicAuth/mTLS), and Observability (slog, OpenTelemetry, Prometheus).
- Subprotocol negotiation for multi-version CSMS; `Conn.Subprotocol()` /
  `Client.NegotiatedProtocol()`.
- Tooling: `gocpp-validate` (schema validation CLI) and `gocpp-sim` (scenario-driven
  charge-point simulator).
- 2.0.1→2.1 message-set diff/changelog generator.
- Conformance test suite (validation tables + direction) across all 188 messages of
  1.6/2.0.1/2.1, ported from lorenzodonini/ocpp-go and extended for 2.1.
- Benchmarks (codec/RTT/concurrent/memory), build-tagged soak test, and the
  `core/codec` JSON seam.
- Tolerant schema-validation mode (`csms.WithTolerantSchema()` / `cp.WithTolerantSchema()`):
  log a warning and process the message instead of rejecting, for vendor quirks (OQ-19).
- `csms.WithCPIDExtractor` for dynamic WebSocket path routing such as `/{org}/{cpId}` (#364).
- `csms.WithDuplicatePolicy` (`CloseExisting` default, or `RejectNew` → HTTP 409) (#376).
- Connection metadata accessors on `csms.Conn`: `RemoteAddr()`, `RequestHeader()`, `TLS()`,
  `Subprotocol()` (#315/#334/#343).
- `csms.CallRaw` for sending untyped CSMS→CP operations (symmetric with `cp.CallRaw`).
- OpenTelemetry metrics implementation (`core/observability/metrics/otel`).
- End-to-end OCPP 1.6 interop suite driving the gocpp CSMS against ocpp-cp-simulator
  (`examples/csms-full/interop/`).
- Addon modules under `addons/` (each a nested module so heavy deps stay out of the core
  tree): `router-redis` and `router-nats` (`storage.MessageRouter` for multi-instance CSMS),
  `router-temporal` (durable Temporal-backed routing, experimental), `statefsm` (OCPP 1.6
  connector state machine), and `tenant` (multi-tenant partitioning).

### Changed
- **BREAKING:** `auth.Authenticator.Authenticate` now takes the parsed charge point id —
  `Authenticate(r *http.Request, cpID string) (Identity, error)` (#352). Custom
  `Authenticator` implementations must add the `cpID` parameter. For `BasicAuth`, the
  `VerifyBasic` verifier now receives the path-parsed `cpID` as its first argument (was the
  HTTP Basic username); the username is preserved as `Identity.Credential`.
- `WithStrictSchema(false)` now explicitly selects "off" (no validation); use
  `WithTolerantSchema()` for the warn-and-pass behavior.

### Fixed
- csms data race: a connection was discoverable via `Get` before its context was
  initialized.
- Unrecovered handler panic crashed the process; handlers now reply `InternalError` and
  the connection survives.
- Call metrics (`gocpp_calls_total`, `gocpp_call_duration_seconds`) were never recorded —
  the dispatcher's `CallStarted`/`CallCompleted` hooks are now invoked on both the inbound
  handler and outbound `DoCall` paths.

### OCPP spec compatibility
- OCPP 1.6 (edition 2 + Security Whitepaper), 2.0.1, 2.1.

[Unreleased]: https://github.com/shiv3/gocpp/compare/v0.4.0...HEAD
[0.4.0]: https://github.com/shiv3/gocpp/releases/tag/v0.4.0
[0.3.3]: https://github.com/shiv3/gocpp/releases/tag/v0.3.3
[0.3.2]: https://github.com/shiv3/gocpp/releases/tag/v0.3.2
[0.3.1]: https://github.com/shiv3/gocpp/releases/tag/v0.3.1
[0.3.0]: https://github.com/shiv3/gocpp/releases/tag/v0.3.0
[0.2.0]: https://github.com/shiv3/gocpp/releases/tag/v0.2.0
[0.1.3]: https://github.com/shiv3/gocpp/releases/tag/v0.1.3
[0.1.2]: https://github.com/shiv3/gocpp/releases/tag/v0.1.2
[0.1.1]: https://github.com/shiv3/gocpp/releases/tag/v0.1.1
[0.1.0]: https://github.com/shiv3/gocpp/releases/tag/v0.1.0
