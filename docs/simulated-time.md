# Running at simulated / accelerated time

A simulator that drives a CSMS and a fleet of stations faster than real time (or
at a chosen date) needs every protocol timer and every timestamp in gocpp to
follow its clock. `core/clock` is that seam. The default is the wall clock, so a
program that never sets a clock behaves exactly as before.

```go
clk := clock.NewManual(time.Date(2031, 3, 4, 5, 6, 7, 0, time.UTC)) // or your own clock.Clock

srv := csms.NewServer(csms.WithClock(clk), ...)
st := cp.NewClient("CP_1", url, cp.WithClock(clk), cp.WithHeartbeatInterval(5*time.Minute))

clk.Advance(36 * time.Hour) // timers due on the way fire in deadline order
```

`clock.Clock` is four methods (`Now`, `AfterFunc`, `NewTimer`, `NewTicker`). Pass
your simulator's clock if it implements them, or use `clock.NewManual` in tests.
Give the server and every client the same clock, otherwise a station on the wall
clock is measured against a server on simulated time.

## What follows the clock

| Area | Option | Detail |
| --- | --- | --- |
| Outbound call timeout | `WithCallTimeout` + `WithClock` | `dispatcher.Config.CallTimeout` is counted on the clock |
| Inbound handler timeout | `dispatcher.Config.HandlerTimeout` | the handler context ends with `context.DeadlineExceeded` when the clock passes it; `ctx.Deadline()` reports none on a non-wall clock |
| Read-idle watchdog (offline detection) | `WithWebSocketReadTimeout` | a silent station is closed after the timeout of clock time |
| WebSocket ping pacing | `WithWebSocketPingInterval` | the interval between pings; the pong wait is wall time (below) |
| Heartbeat sent by a station | `cp.WithHeartbeatInterval`, `Client.SetHeartbeatInterval` | ticker on the clock |
| Heartbeat answered by a gateway | `csms.WithEdgeHeartbeat` | `currentTime` is the server clock, so stations sync to simulated time |
| Reconnect back-off | `cp.WithReconnectBackoff` | the wait between attempts is a clock timer |
| Offline queue call timeout | `cp.WithOfflineQueue` | per queued call, on the clock |
| Inbound message rate limit | `dispatcher.Config.InboundRate` | the token bucket refills with clock time |
| Tenant message limits | `csms.WithTenantLimits` | same bucket, on the server clock |
| Bad-frame window | `dispatcher.Config.BadFrameWindow` | on the clock |
| Gateway auth-decision cache | `csms.WithGatewayAuthCache` | TTL and stale window on the server clock |
| Timestamps | `Conn.Stats()`, session events, `SessionClosed` duration, frame observer `Time` | clock time |

Your handlers fill the response timestamps. A handler that answers
BootNotification or Heartbeat `currentTime`, or checks an idTag, reservation or
charging-profile validity, reads the clock through
`csms.NowFromContext(ctx)` (or `dispatcher.NowFromContext(ctx)`, or
`Server.Clock()` / `Client.Clock()`). gocpp itself holds no idTag cache,
reservation table or charging-profile store, so there is nothing to inject for
them: they use whatever time your handler passes in. `addons/statefsm`
(`WithClock`), the in-memory session registry (`memory.WithClock`) and the
route-policy engine (`routepolicy.WithClock`) already took a clock and keep their
`func() time.Time` options.

## What stays on wall time, and why

- Write timeout and write watchdog, the WebSocket pong wait, the dial and TLS
  handshake timeouts: they bound real socket I/O. A simulated hour must not make
  a healthy connection time out because the I/O took a few microseconds of real
  time, so these do not follow the clock.
- Accept rate limit (`WithAcceptRateLimit`), `Server.Drain` pacing and its
  window: they protect real listeners and operate on real deploys.
- Session-registry lease and heartbeat (`csms` cluster mode with Redis, NATS
  and so on) and the absolute deadlines gateways and backends exchange: they are
  shared with other processes whose clocks the simulator does not control.
- Metrics latencies (call duration, ping latency): they report real processing
  time.
- `compat/ocppgo`: the ocpp-go API has no clock; `types.NewDateTime()` is
  `time.Now()` as in ocpp-go. Pass explicit times.
- `cmd/gocpp-csms`, `cmd/gocpp-gateway` and the other binaries run on wall time.
- Addon infrastructure (gRPC and NATS links, Redis routers, rollout controller,
  Temporal router): network and lease timing.

## Known limits

- Real network round trips take real time. If the simulator advances the clock
  much faster than I/O completes, a call can time out before its response is
  read. Advance in steps and let the connection settle, or raise the call timeout.
- The default read timeout (60 s) runs on the injected clock and closes idle links: with a simulated clock set `WithWebSocketReadTimeout(0)` or keep every station sending.
- Advancing past the read timeout or the ping interval with no traffic closes
  idle connections, as in production: keep stations sending Heartbeats on the
  same clock, or disable the watchdog (`WithWebSocketReadTimeout(0)`) for a test.
- `clock.Manual` runs `AfterFunc` callbacks in their own goroutine, like the
  standard library; the effect of a fired timer is visible shortly after
  `Advance` returns, not synchronously.
- The reconnect back-off's overall limit (`maxElapsed` of `WithReconnectBackoff`) is
  measured by the back-off library on wall time; the waits between attempts follow
  the clock.
- `context.WithDeadline` and `time.AfterFunc` in your own handlers are yours:
  use `clock.WithTimeout(ctx, clk, d)` and `Clock.AfterFunc` there.
- `testing/synctest` keeps working for code that stays on the wall clock; it
  cannot drive real sockets, which is the case a `clock.Clock` covers.
