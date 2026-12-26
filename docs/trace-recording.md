# Recording station traffic as Open OCPP Trace

gocpp can write what stations do on the wire as
[Open OCPP Trace](https://github.com/open-ocpp-trace/sdk) v1.1 JSONL: one JSON object
per OCPP-J frame, both directions, so the file can be analysed and replayed by other
tools. There are three ways to record:

| Where | Use it when |
| --- | --- |
| `gocpp-trace-proxy` | You want to record a real station talking to **any** CSMS (not gocpp). |
| `gocpp-gateway serve --trace-output FILE` | Your connection tier is the gocpp gateway. |
| `gocpp-csms serve --trace-output FILE` | The CSMS is gocpp-csms. |

Recording is off unless you ask for it, and costs nothing when off.

## The record

Every line is one trace record (schema version `1.1`):

```json
{"schemaVersion":"1.1","timestamp":"2026-07-14T02:00:00.123Z","ocppVersion":"1.6","transport":"json","chargePointId":"CP001","direction":"cp-to-csms","messageType":"CALL","messageId":"abc-1","action":"BootNotification","payload":{"chargePointVendor":"Example","chargePointModel":"Sim"},"raw":"[2,\"abc-1\",\"BootNotification\",{...}]"}
```

- `direction` is `cp-to-csms` or `csms-to-cp`; `ocppVersion` comes from the negotiated
  WebSocket subprotocol (`ocpp1.6` gives `1.6`).
- `raw` is the frame text exactly as it crossed the wire (unless redacted, see below).
- `action` is back-filled on `CALLRESULT` and `CALLERROR` records by matching the message
  id to the call in the other direction. Calls waiting for an answer are remembered up to
  10000 (oldest forgotten first), so a result whose call is long gone is written without
  an action.
- `connectorId` is set only when the call says it: `connectorId` (1.6) or
  `evse.connectorId` (2.x). Its result carries the same value.
- `error` is `{code, description, details}` on `CALLERROR`.
- Anything else the recorder has to say goes in `meta`, never in a new top-level field.

### Odd frames are recorded too

A frame that does not parse is still written, with `raw` kept and whatever could not be
read left out, and `meta.malformed` saying why:

- not JSON, not an array, or no numeric type and string id: no `messageType` and no
  `messageId`;
- wrong element count, or a non-string action: the type and id are kept;
- a message type the v1.1 schema has no value for (OCPP 2.1 `CALLRESULTERROR` and
  `SEND`): no `messageType`, with `meta.messageTypeId` holding the number.

The v1.1 schema requires `messageType`, so those records are **not schema-valid**; the
format's own documentation lists unparseable frames as an open question. Consumers that
validate strictly will reject exactly these lines, which are the ones worth looking at.
Other markers: `meta.binary` (a WebSocket binary frame, proxy only), `meta.rawBase64` (the
frame was not valid UTF-8, so `raw` has replacement characters and this holds the exact
bytes), `meta.writeError` (the frame could not be written to the peer; gateway and csms
only), `meta.redacted`.

### What is not recorded

Only OCPP frames are records. WebSocket **pings, pongs and close frames, close codes,
connect and disconnect times and HTTP headers are not recorded**: the format has no place
for them besides `meta` of a message. The proxy logs close codes and reasons on stderr.

## gocpp-trace-proxy

```text
station  --ws://proxy:9000/ocpp/CP001-->  gocpp-trace-proxy  --wss://csms.example/ocpp/CP001-->  CSMS
```

```sh
go install github.com/shiv3/gocpp/cmd/gocpp-trace-proxy@latest
gocpp-trace-proxy --listen :9000 --upstream wss://csms.example.com --trace-output trace.jsonl
```

| Flag | Meaning |
| --- | --- |
| `--listen` | Where stations connect (default `:9000`, plain `ws://`). |
| `--upstream` | The CSMS base `ws://` or `wss://` URL. The station's request path and query are appended: `/ocpp/CP001` here becomes `wss://csms.example.com/ocpp/CP001`. The last path segment is the station id. |
| `--trace-output FILE` | One file for all stations (appended to, created `0600`). |
| `--trace-dir DIR` | One `<stationId>.jsonl` per station instead. |
| `--redact-idtags` | Pseudonymise idTag / idToken values (below). |
| `--upstream-ca FILE` | Extra CA certificates to trust for the upstream, besides the system roots. |
| `--upstream-insecure-skip-verify` | Do not verify the upstream certificate. Upstream TLS is verified by default. |

What it relays, in both directions and unchanged: the offered subprotocols go to the
upstream and **the one the CSMS picks is the one the station is given** (a refused upgrade,
for example 401 with `WWW-Authenticate`, is passed back as is), the `Authorization`
header (Basic auth) goes upstream, text and binary messages are copied byte for byte, and a
close from either side is mirrored to the other with the same status code and reason
(1005, 1006 and 1015, which cannot be sent, become 1000). Pings are not forwarded
byte for byte: each leg answers the pings it receives, and a ping on one leg triggers a
ping on the other, so keepalives still reach both ends (payloads are not carried over).
Messages are recorded before they are forwarded, so a result never precedes its call in
the file. If writing the trace fails, the proxy logs it and keeps relaying. Messages up to
4 MiB are relayed.

The proxy listens for plain `ws://`; to accept `wss://` from stations, put a TLS
terminator in front of it. Stations that authenticate with a client certificate to the
CSMS cannot be proxied this way.

### Record a real station

1. Run the proxy on a host the station can reach:

   ```sh
   gocpp-trace-proxy --upstream wss://csms.example.com --trace-dir traces --redact-idtags
   ```

2. In the station's configuration, change the CSMS URL to
   `ws://<proxy-host>:9000/<same path as before>/<stationId>`. Keep the credentials and the
   subprotocol the station was already using: they are passed through to the CSMS.
3. Let the station do its things: boot, authorize with a card, charge, stop, reboot. Stop
   the proxy with Ctrl-C when done; files are flushed after every record, so a crash loses
   nothing already seen.
4. Check `traces/<stationId>.jsonl` (`jq -c '[.direction,.messageType,.action]' file`), and
   hand it to the analysis or replay tool of your choice.

## Redaction

The `Authorization` header is **never written**: headers are not part of the trace at all.

`--redact-idtags` replaces the values of OCPP 1.6 `idTag` and `parentIdTag` and of OCPP 2.x
`idToken.idToken`, `groupIdToken.idToken` and `additionalInfo[].additionalIdToken`, wherever
they appear in a payload (lists and nested objects included), in `payload` **and** `raw`.
A token becomes `TOKEN-0001`, `TOKEN-0002` and so on in order of first sight: the same
token has the same pseudonym everywhere in the run, across stations and files, and the
mapping is kept in memory only and never written. Relaying is unaffected: the CSMS still
sees the real tokens.

Limits, so a shared file is not a surprise: with redaction `raw` is re-serialised
compactly around the replaced values (key order and other values are kept); for a frame
that does not parse, tokens already seen are replaced textually and a first-seen token in
such a frame is not; tokens are only recognised in the fields above, so a token
embedded in free text, a vendor `DataTransfer` payload or a station's own id (for example
`chargePointSerialNumber`, `iccid`, `imsi`, or the station id itself) is **not** redacted.
Look at the file before publishing it.

## `--trace-output` on gocpp-csms and gocpp-gateway

```sh
gocpp-csms serve --trace-output trace.jsonl
gocpp-gateway serve --id gw-1 ... --trace-output trace.jsonl   # or TRACE_OUTPUT=
```

The recorder hangs on `csms.WithFrameObserver`, the lowest hook that sees every raw frame
of every connection in both directions, including frames that fail to parse, in embedded
and gateway mode alike (a gateway records what its stations send and what it writes to
them, whichever tier answered). The server side is the CSMS: frames received are
`cp-to-csms`, frames written `csms-to-cp`. It does not replace `--tap-jsonl` (a lossy
bounded export of frame and session events in gocpp's own format) or `--record` /
`--record-frames` of gocpp-csms (the frozen legacy NDJSON); they can all be on at once.

The observer runs on the connection's goroutine, so it only copies the frame and does a
non-blocking send to a queue of 8192 frames; one goroutine correlates, serialises and
writes. If the disk cannot keep up and the queue is full, frames are **dropped, not
waited for**, and the count is logged on shutdown. Idtags are recorded as sent (there is
no redaction on these two flags: they run inside your own infrastructure).

### Cost

Measured with `go test -bench` on one development machine: about 160 ns and one small
allocation per frame on the connection's goroutine; about 11 microseconds of CPU per
record on the writer goroutine (parse, correlate, marshal, one `write` per record), so
roughly 90000 frames a second per recorder before the queue starts to fill. With the flag
off nothing is installed.
