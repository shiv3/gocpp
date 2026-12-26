# gocpp

A generics-first **OCPP** (Open Charge Point Protocol) implementation in Go,
supporting **OCPP 1.6, 2.0.1, and 2.1** from a single module.

> Status: pre-v1, under active development. Public API may still change before v1.0.

## Why gocpp

A from-scratch alternative to `lorenzodonini/ocpp-go` (and a
[drop-in replacement](#drop-in-replacement-for-ocpp-go) for it) with:

- **All three versions** (1.6 / 2.0.1 / 2.1) generated from the official OCA JSON
  schemas — no hand-written, drift-prone message structs.
- **Generics-first API** — typed `On[Req,Resp]` handlers and `Call[Req,Resp]`, so
  request/response types are inferred from a single message value.
- **Context-native concurrency** — every connection owns one reader
  goroutine (about 13 KB RSS idle) bound to a `context`; handlers run on short-lived
  goroutines or an optional warm worker pool; teardown flows from one `cancel(cause)`. Race- and
  goroutine-leak-tested (`-race` + `goleak`).
- **Two-layer validation, opt-in** — JSON-Schema validation against the embedded official
  schemas (source of truth), plus generated `validate` struct tags. **Wire validation is off
  by default**: nothing is checked until you set a schema mode (see [Validation](#validation);
  `WithLenientSchema()` is the recommended production setting).
- **Pluggable** Storage / Auth / Observability with in-memory / NoOp defaults and
  Prometheus + OpenTelemetry adapters.

What gocpp changes compared with ocpp-go v0.19.0, with a repro program for each point,
and what it does not change, is written up in
[docs/ocpp-go-structural-issues.md](docs/ocpp-go-structural-issues.md).

## Install

```sh
go get github.com/shiv3/gocpp
```

Requires Go 1.26+ (see `go.mod`).

Addons are separate modules (`go get github.com/shiv3/gocpp/addons/link-grpc@v0.3.0`).
The gateway tools `gocpp-gateway` and `gocppctl` are attached as binaries to each
[release](https://github.com/shiv3/gocpp/releases); to build from source, clone the
repository and run `go build` in `cmd/gocpp-gateway` or `cmd/gocppctl` (their
`go.mod` files build against the checkout, so `go install ...@version` is not supported).

## Drop-in replacement for ocpp-go

Already on `lorenzodonini/ocpp-go`? You can move a server to the gocpp runtime
**without changing application code** in most cases: the compatibility module has the
public API of ocpp-go v0.19.0 (checked with `apidiff` in CI) and runs ocpp-go's own
test suites on gocpp. The only intentional API differences are OCPP 2.0.1 (and a few
1.6) types corrected to the OCA schemas, e.g. `CompositeSchedule`; code that uses them
may need small edits — see
[Breaking changes vs upstream v0.19.0](compat/ocppgo/README.md#breaking-changes-vs-upstream-v0190-schema-conformance).
Add one `replace` line to your `go.mod`:

```
replace github.com/lorenzodonini/ocpp-go => github.com/shiv3/gocpp/compat/ocppgo v0.19.0-gocpp.4
```

Then `go mod tidy` and build as before. What changes at runtime (server side):

- one reader goroutine per connection and no shared dispatcher lock, so a stalled
  or silent charger cannot freeze the others;
- a panicking handler is answered with `InternalError` instead of crashing the process;
- close codes are sent as close frames; outbound calls are ordered per charge point;
- optional admission control, paced drain, metrics and tracing via the extra
  `github.com/lorenzodonini/ocpp-go/compat` package.

`OCPPGO_COMPAT_RUNTIME=legacy` switches back to ocpp-go's original code path without
a rebuild. The client side stays ocpp-go's own implementation. Details and known
differences: [compat/ocppgo/README.md](compat/ocppgo/README.md). To migrate to the native
gocpp API instead, see [docs/migration-from-ocpp-go.md](docs/migration-from-ocpp-go.md).

## Quick start

### CSMS (central system)

```go
import v16h "github.com/shiv3/gocpp/v16/handlers"

// Embed Unimplemented and override only the messages you handle; the rest
// return a NotSupported CallError automatically.
type csmsHandler struct{ v16h.UnimplementedCSMSHandler }

func (csmsHandler) OnBootNotification(ctx context.Context, c *csms.Conn, req v16msg.BootNotificationRequest) (v16msg.BootNotificationResponse, error) {
    return v16msg.BootNotificationResponse{
        Status:      v16msg.RegistrationStatusAccepted,
        CurrentTime: time.Now(),
        Interval:    300,
    }, nil
}

func main() {
    srv := csms.NewServer(csms.WithSubProtocols("ocpp2.1", "ocpp2.0.1", "ocpp1.6"))
    if err := v16h.RegisterCSMS(srv, csmsHandler{}); err != nil {
        log.Fatal(err)
    }
    log.Fatal(srv.ListenAndServe(":8080")) // ws://host:8080/ocpp/{cpId}
}
```

> Need just one message, or dynamic registration? The lower-level
> `csms.On(srv, v16p.BootNotification, handlerFunc)` registers a single handler.

### Charge point (client)

```go
import v16client "github.com/shiv3/gocpp/v16/client"

client := cp.NewClient("CP_1", "ws://localhost:8080/ocpp/CP_1", cp.WithSubProtocols("ocpp1.6"))
if err := client.Connect(ctx); err != nil { log.Fatal(err) }
defer client.Close()

// Typed send methods: one method per CP-originated message.
cpc := v16client.NewCP(client)
resp, err := cpc.BootNotification(ctx, v16msg.BootNotificationRequest{
    ChargePointVendor: "Acme", ChargePointModel: "Model-X",
})
```

> The wrapper embeds `*cp.Client`, so `cpc.Connect`, `cpc.Close`, etc. still work. The
> low-level `cp.Call(ctx, client, v16p.BootNotification, req)` remains available if you
> need it.

Runnable examples: [`examples/csms-minimal`](examples/csms-minimal),
[`examples/cp-minimal`](examples/cp-minimal).

## Packages

| Import | Purpose |
|---|---|
| `csms` | CSMS server: `NewServer`, `On`, `Call`, `Get` |
| `cp` | Charge point client: `NewClient`, `Connect`, `On`, `Call`, `Run` |
| `v16`, `v201`, `v21` | Per-version metadata + `RegisterSchemas` |
| `v16/messages`, `…/profiles` | Generated message structs + `ocppj.Message` profile vars |
| `v16/client`, `…/client` | Typed send methods: `NewCP(c).BootNotification(…)`, `NewCSMS(conn).Reset(…)` (+ `…Async`) |
| `v16/handlers`, `…/handlers` | Typed handler interfaces + one-call `RegisterCP` / `RegisterCSMS` |
| `core/ocppj` | OCPP-J framing (Call/CallResult/CallError), errors |
| `core/dispatcher` | Version-agnostic connection lifecycle + pending-call tracking |
| `core/schema` | JSON-Schema validator + registry |
| `core/auth` | `Authenticator`: `None`, `BasicAuth`, `BasicAuthStrict`, `MTLSFromClientCert` |
| `core/storage` (+ `/memory`) | `ConnectionRegistry`, `MessageRouter` (used by csms; deprecated, see `gateway.Downstream`), `TransactionStore`, `ConfigStore` (extension points for your handlers; csms does not use them itself) |
| `core/observability` (+ `/metrics/{prom,otel}`) | `Metrics` (NoOp/Prometheus/OpenTelemetry), OTel tracer |

## Addons

Optional extensions live under [`addons/`](addons/), each a **separate nested module** so
their heavy dependencies stay out of the core dependency tree:

| Addon | Purpose |
|---|---|
| [`addons/router-redis`](addons/router-redis/) | `storage.MessageRouter` over Redis Pub/Sub (multi-instance CSMS; deprecated, see docs/clustering.md) |
| [`addons/router-nats`](addons/router-nats/) | `storage.MessageRouter` over NATS request/reply (deprecated, see docs/clustering.md) |
| [`addons/router-temporal`](addons/router-temporal/) | Durable Temporal-backed `MessageRouter` (experimental; deprecated, see docs/clustering.md) |
| [`addons/registry-redis`](addons/registry-redis/) | `storage.SessionRegistry` on Redis (gateway mode, see docs/gateway.md) |
| [`addons/link-grpc`](addons/link-grpc/) | gRPC link between gateways and backends (see docs/gateway.md) |
| [`addons/link-nats`](addons/link-nats/) | NATS link between gateways and backends (see docs/gateway.md) |
| [`addons/rollout`](addons/rollout/) | Automatic promotion of a backend canary: stages, gates, auto-rollback (see docs/rollout.md) |
| [`addons/statefsm`](addons/statefsm/) | OCPP 1.6 connector state-machine helper |
| [`addons/tenant`](addons/tenant/) | Multi-tenant partitioning of the pluggable stores |

```sh
go get github.com/shiv3/gocpp/addons/router-redis
```

See [addons/README.md](addons/README.md) for details.

## Stability

The core API (`csms.NewServer`, `On`, `Call`, `Send`, `Get`, `cp`, the generated
message packages, `core/ocppj`, `core/schema`, `core/auth`) is the stable surface.
The split deployment (gateway mode, see [docs/gateway.md](docs/gateway.md)) is
**experimental** until v1.0: `csms.NewGatewayServer`, `WithGatewayLink`,
`WithSplitInProcess`/`WithSplitLink`, `WithRouter`, `WithTenantLimits`,
`Server.Drain`, package `gateway` and its subpackages, `storage.SessionRegistry`,
`PolicyStore`, `RouteWriter`, `StateStore`, the low-level `core/dispatcher` hooks
(`Pipeline`, `InboundGate`, `Conn.SetAttachment`, `Quiesce`, `TryDrain`,
`ForceDrain`, `WithSentHook`, `ConnMetadata.Owner`) and the addons `link-grpc`,
`link-nats`, `registry-redis` and `rollout`. These carry "Experimental: this API
may change before v1.0." in their doc comments and may change in minor releases;
see "Stability" in docs/gateway.md for the full list.

## Validation

**Default: off.** A server or client built without a schema option validates nothing on the
wire, even if you pass `WithSchemaRegistry`: the registry only supplies the schemas that a mode
uses. Set a mode explicitly. For production, use `WithLenientSchema()` (rejects structurally
broken messages and repairs the usual charger mistakes; about +0.35 core at 30k msg/s, see
[docs/performance.md](docs/performance.md#schema-validation-cost)), or `WithTolerantSchema()` to
only log violations while you assess a fleet. `WithStrictSchema(true)` suits test chargers and
simulators that must be exact.

What "off" means for your handlers: the typed decode is plain `encoding/json`. A required
field the peer left out arrives as its Go zero value, keys match case-insensitively, and
unknown or duplicate keys are accepted. For OCPP the zero value often means something: a
1.6 StatusNotification without `connectorId` reaches the handler as connector 0, "the charge
point as a whole", and is answered CALLRESULT, where OCPP-J 1.6 §4.2.3 and OCPP 2.0.1 Part 4
§4.2.3 expect a CALLERROR (OccurrenceConstraintViolation). Required fields are not pointers,
so a handler cannot tell "absent" from "0". Turn validation on unless every peer is trusted.

Layer 1 (wire): enable schema validation on the connection so malformed inbound messages are
rejected with a `CallError` before reaching your handler. `WithValidation` sets the registry
and the mode in one option (strict shown; `dispatcher.SchemaModeLenient` for production):

```go
reg := schema.NewRegistry()
v201.RegisterSchemas(reg)
srv := csms.NewServer(
    csms.WithSubProtocols("ocpp2.0.1"),
    csms.WithValidation(reg, dispatcher.SchemaModeStrict),
)
```

The separate `WithSchemaRegistry(reg)` plus `WithStrictSchema(true)` /
`WithLenientSchema()` / `WithTolerantSchema()` do the same. A mode without a registry
validates nothing; `NewServer` and `NewClient` log a warning for it.

Schema handling is three-state. With a registry set:

- `WithStrictSchema(true)` — reject invalid messages with `FormationViolation`.
- `WithTolerantSchema()` — log a warning and process anyway (for real chargers that send
  undefined enums or extra fields).
- `WithLenientSchema()` — reject structurally broken messages, log and pass benign
  violations, and repair values real chargers commonly get wrong before decoding: enum
  case, near-RFC3339 timestamps (zone-less, space separator, `+0900`, lowercase `t`/`z`;
  zone-less values use UTC or `WithLenientTimeLocation`), and quoted numbers/booleans or
  numbers where a string is expected (only when the conversion is lossless).
- `WithStrictSchema(false)` — validation off. **This is the library default**: with no
  schema option set, nothing is validated, even if a registry is configured. Lenient is
  opt-in (only the bundled load-test harness enables it by default).

Layer 2 (the generated `validate` struct tags) is available to application code that calls the
validator on a decoded message; the dispatcher's own inbound check is layer 1 and only runs when a
schema mode is set.

`cp.WithTolerantSchema()` / `cp.WithStrictSchema()` do the same on the charge-point side.

## Production features

```go
metrics, err := otelmetrics.New(meterProvider) // OpenTelemetry metrics (or prom.New(reg), which returns only the Metrics)
if err != nil { log.Fatal(err) }

srv := csms.NewServer(
    csms.WithAuthenticator(auth.BasicAuth(verify)),     // Security Profile 1/2 (verify(cpID, password) (auth.Identity, error))
    csms.WithMetrics(metrics),
    csms.WithTracerProvider(tp),                        // OpenTelemetry spans
    csms.WithConnectionRegistry(myRegistry),            // pluggable
    csms.WithCPIDExtractor(extractCPID),                // dynamic path routing, e.g. /{org}/{cpId}
    csms.WithDuplicatePolicy(csms.DuplicatePolicyRejectNew), // or CloseExisting (default)
)
```

Handlers can read connection metadata from the `*csms.Conn`:
`c.RemoteAddr()`, `c.RequestHeader()`, `c.TLS()`, `c.Subprotocol()`. The authenticator
receives the parsed charge point id: `Authenticate(r *http.Request, cpID string)`. To send
an untyped CSMS→CP operation, use `csms.CallRaw(ctx, conn, action, payloadJSON)`.

## Tooling

```sh
go install github.com/shiv3/gocpp/cmd/gocpp-validate@latest
go install github.com/shiv3/gocpp/cmd/gocpp-sim@latest
go install github.com/shiv3/gocpp/cmd/gocpp-csms@latest
go install github.com/shiv3/gocpp/cmd/gocpp-trace-proxy@latest
```

- `gocpp-validate --version 2.0.1 --action BootNotification msg.json` — validate a
  message against the official schema.
- `gocpp-sim run -s scenario.yaml` — drive a simulated charge point through a YAML
  scenario against a CSMS; exits 1 when any step fails.
- `gocpp-csms serve` — a standalone test CSMS for charge points to dial into: OCPP
  1.6, 2.0.1 and 2.1 on one port, optional TLS/mTLS and Basic Auth, schema-valid
  answers to every charge point action, transaction tracking, a generic command API
  for every CSMS-initiated action, `/healthz`, `/readyz` and Prometheus `/metrics`.
  `gocpp-csms --version 1.6` is the single-version mode of the ocpp-cp-simulator e2e
  suite (frame recorder on stdout, control API to send commands and switch the
  answers). See [docs/gocpp-csms.md](docs/gocpp-csms.md).
- `gocpp-trace-proxy --upstream wss://csms.example --trace-output trace.jsonl` — a
  transparent proxy that records what real stations do on the wire as Open OCPP
  Trace JSONL (also `--trace-output` on `gocpp-csms` and `gocpp-gateway`). See
  [docs/trace-recording.md](docs/trace-recording.md).

## Testing

```sh
make test          # go test ./...
make test-race     # go test -race ./...
make codegen       # regenerate v16/v201/v21 from schemas/
```

The `internal/conformance` suite ports lorenzodonini/ocpp-go's per-message test cases
(validation tables + direction enforcement) across all 194 messages of 1.6/2.0.1/2.1 (39 + 64 + 91 generated profiles).

## Documentation

- [docs/usage.md](docs/usage.md) — usage guide
- [docs/architecture.md](docs/architecture.md) — design & concurrency model
- [docs/migration-from-ocpp-go.md](docs/migration-from-ocpp-go.md) — moving from ocpp-go (native API or drop-in)
- [compat/ocppgo/README.md](compat/ocppgo/README.md) — the ocpp-go drop-in module
- [docs/ocpp-go-structural-issues.md](docs/ocpp-go-structural-issues.md) — reproducible design issues of ocpp-go v0.19.0, how gocpp behaves, and the limits of both

## License

MIT
