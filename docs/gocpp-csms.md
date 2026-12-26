# gocpp-csms: a standalone test CSMS

`gocpp-csms` is a small central system (CSMS) built on gocpp for testing charge
points: real chargers, simulators and charge-point code under test dial into it, it
answers with sensible defaults, records what they send, and lets a test send
CSMS-initiated commands and change its answers over an HTTP control API.

```sh
go install github.com/shiv3/gocpp/cmd/gocpp-csms@latest
```

The binary is also in the release archives next to `gocpp-validate` and `gocpp-sim`.
It lives in the root module, so `go install ...@<version>` works with any tag or
pseudo-version.

It is the CSMS used by the e2e suite of
[ocpp-cp-simulator](https://github.com/shiv3/ocpp-cp-simulator), which used to carry
its own copy under `e2e/csms/`. The mode that suite uses is described below as the
**legacy e2e mode**; its interface is frozen and pinned by
`cmd/gocpp-csms/legacy_contract_test.go`.

The **serve mode** (`gocpp-csms serve`) is the configurable CSMS for everything else:
one listener for OCPP 1.6, 2.0.1 and 2.1, TLS, mTLS and Basic Auth, health, readiness
and Prometheus endpoints, a generic command API for every CSMS-initiated action, and
schema-valid answers to every charge-point-initiated action. New features are opt-in
flags and endpoints of the serve mode; the legacy e2e mode does not change.

| Started as | Mode |
|---|---|
| `gocpp-csms --version 1.6\|2.0.1\|2.1` | legacy e2e mode (frozen) |
| `gocpp-csms serve [flags]` | serve mode |
| `gocpp-csms` (nothing) | usage error, exit status 2 (kept from the legacy contract) |

## Legacy e2e mode

```sh
gocpp-csms --version 1.6      # or 2.0.1, 2.1; env GOCPP_CSMS_VERSION
```

One process serves one OCPP version (WebSocket subprotocol `ocpp1.6`, `ocpp2.0.1`
or `ocpp2.1`). It opens two listeners on ephemeral loopback ports:

- the OCPP listener: a charge point dials `ws://127.0.0.1:<ocpp>/ocpp/<cpId>`
  (no TLS, no authentication);
- the control listener: `http://127.0.0.1:<http>`.

A missing or unknown `--version` prints a message on stderr and exits with status 2
(without `--version` the message points at `gocpp-csms serve`).
SIGINT or SIGTERM shuts both listeners down, flushes stdout and exits 0. All logs go
to stderr.

### stdout

The first stdout line announces the ports and is flushed at once:

```
E2E_CSMS_PORTS {"ocpp":40123,"http":40124}
```

Every following line is one NDJSON record of a CALL the charge point sent and the
CSMS handled, written before the CSMS answers it:

```json
{"seq":1,"cpId":"CP1","action":"BootNotification","payload":{"chargePointModel":"M","chargePointVendor":"V"}}
```

`seq` starts at 1 and counts across all connections. Inbound handlers run one at a
time over the whole process, so `seq` order is the order the frames arrived in.
`payload` is the decoded request encoded again (not the raw frame). Actions without a
handler are answered with a `NotSupported` CALLERROR and are not recorded.

Handled actions:

| Version | Actions |
|---|---|
| 1.6 | BootNotification, Heartbeat, StatusNotification, Authorize, StartTransaction, StopTransaction, MeterValues, DataTransfer |
| 2.0.1, 2.1 | BootNotification, Heartbeat, StatusNotification, Authorize, TransactionEvent, MeterValues, NotifyReport, DataTransfer |

### Default answers

- BootNotification: `Accepted`, `interval` 300, `currentTime` now (UTC).
- Heartbeat: `currentTime` now.
- Authorize: status `Accepted` (`idTagInfo` in 1.6, `idTokenInfo` in 2.x).
- 1.6 StartTransaction: `idTagInfo` `Accepted` and a `transactionId` from a
  process-wide counter starting at 1. StopTransaction: `{}`.
- 2.x TransactionEvent: `{}` (an `idTokenInfo` is added only while an authorization
  policy other than `accept-all` is active).
- DataTransfer: `Accepted`. StatusNotification, MeterValues, NotifyReport: `{}`.

Decimals (for example a charging schedule `limit`) are written as JSON numbers.

### Control API

Every answer is `{"ok":bool,"result":...,"error":"..."}` with `Content-Type:
application/json`; `result` and `error` are left out when empty. A wrong method
answers 405.

**`GET /healthz`** answers `{"ok":true}`.

**`POST /command`** sends one CSMS-initiated message. The body names the charge point
and the action, with the request fields at the top level as in OCPP:

```json
{"cpId":"CP1","action":"RemoteStartTransaction","connectorId":1,"idTag":"TAG1"}
```

- 400: invalid JSON, missing `cpId` or `action`; 404: the charge point is not
  connected.
- 200 `{"ok":true,"result":<the charge point's response>}` on success.
- 200 `{"ok":false,"error":...}` when the call fails: CALLERROR from the charge
  point, no answer within 5 s, or an action this version does not support here.

Supported actions:

| Version | Actions |
|---|---|
| 1.6 | RemoteStartTransaction, RemoteStopTransaction, Reset, ReserveNow, CancelReservation, SetChargingProfile, ClearChargingProfile, GetCompositeSchedule |
| 2.0.1 | RequestStartTransaction, RequestStopTransaction, Reset, ChangeAvailability, TriggerMessage, UnlockConnector, GetVariables, SetVariables, GetBaseReport, ReserveNow |
| 2.1 | RequestStartTransaction, RequestStopTransaction, UsePriorityCharging, ReserveNow |

`remoteStartId` of RequestStartTransaction is filled from a counter when omitted.

**`/behavior`** switches how the CSMS answers. `GET` returns the state, `POST`
applies a change (unknown fields or invalid values: 400, nothing changed), `DELETE`
restores the defaults. All fields are optional; a field left out keeps its value.

```json
{
  "boot": ["Pending", "Accepted"],
  "bootIntervalSeconds": 300,
  "mode": "accept-all",
  "idTags": [],
  "rateMax": 1,
  "rateWindowMs": 60000
}
```

- `boot`: BootNotification statuses (`Accepted`, `Pending`, `Rejected`) answered in
  order per charge point; the last one repeats. Setting it restarts every charge
  point's position.
- `mode`:
  - `accept-all` (default);
  - `whitelist`: idTags not in `idTags` are `Invalid` (1.6) / `Unknown` (2.x);
  - `blacklist`: idTags in `idTags` are `Blocked`;
  - `rate-limit`: more than `rateMax` authorizations of one idTag within
    `rateWindowMs` are `Blocked` (Authorize and the idTag of
    StartTransaction / TransactionEvent each count);
  - `offline`: open OCPP connections are dropped and new WebSocket upgrades answer
    503 until another mode is set. The control API stays up.

**`/sequence`** runs CSMS-initiated commands in the background:

```json
{"steps":[{"delayMs":500,"command":{"cpId":"CP1","action":"ReserveNow", "...": "..."}},
          {"delayMs":1000,"command":{"cpId":"CP1","action":"CancelReservation","reservationId":1}}],
 "periodMs":10000, "repeat":3}
```

`POST` answers `{"ok":true,"result":{"id":N}}`. Each `command` is a `/command` body;
`delayMs` counts from the previous step. With `periodMs` the whole sequence starts
again that long after the previous round began, `repeat` rounds in total (0 = until
stopped); `repeat` above 1 needs `periodMs`. `GET` lists the runs with the result of
every step so far (`round`, `step`, `ok`, `result`, `error`); `DELETE` stops all
runs.

## Using it from a test harness

1. Start `gocpp-csms --version <v>` with stdout piped.
2. Read lines until one starts with `E2E_CSMS_PORTS `; parse the JSON after it.
3. Poll `GET /healthz` until it answers `{"ok":true}`.
4. Point the charge point at `ws://127.0.0.1:<ocpp>/ocpp/<cpId>`.
5. Treat every later stdout line as a frame record; use `seq` to wait for frames
   sent after a given point.
6. Stop with SIGTERM.

## Serve mode

```sh
gocpp-csms serve                                   # ws://:8080/ocpp/<cpId>, control on 127.0.0.1:8081
gocpp-csms serve --ocpp-addr :443 --tls-cert cert.pem --tls-key key.pem \
  --basic-auth-file chargers.txt --log-level debug
```

One OCPP listener serves every configured version; the WebSocket subprotocol a charge
point offers (`ocpp1.6`, `ocpp2.0.1`, `ocpp2.1`) picks the version of its connection.
The charge point id is the last path segment under the path prefix, so
`/ocpp/CP1` and `/ocpp/site-a/CP1` both connect `CP1` (a prefix without a trailing
slash is treated as if it had one).

### Flags

Every flag has an environment default: `--foo-bar` reads `GOCPP_CSMS_FOO_BAR`; a flag
on the command line wins. An environment value that does not parse is a usage error
(exit status 2).

| Flag | Default | Meaning |
|---|---|---|
| `--ocpp-addr` | `:8080` | OCPP WebSocket listen address |
| `--control-addr` | `127.0.0.1:8081` | control API, `/healthz`, `/readyz`, `/metrics` |
| `--path-prefix` | `/ocpp/` | path charge points dial under; id = last segment |
| `--versions` | `2.1,2.0.1,1.6` | accepted OCPP versions, in order of preference |
| `--tls-cert`, `--tls-key` | | serve `wss://` with this PEM certificate and key |
| `--tls-client-ca` | | require a client certificate signed by this PEM CA bundle (mTLS) |
| `--mtls-match-cpid` | `false` | also require the client certificate's common name to equal the charge point id |
| `--basic-auth-file` | | require HTTP Basic Auth (see below) |
| `--basic-auth-strict-username` | `false` | require the Basic Auth username to equal the charge point id (default: any username with the right password is accepted) |
| `--log-format` | `json` | `json` or `text`, on stderr |
| `--log-level` | `info` | `debug`, `info`, `warn`, `error` |
| `--max-connections` | `0` | simultaneous charge points (0 = unlimited); beyond it upgrades get 503 |
| `--inbound-concurrency` | `0` | inbound handlers running at once over all connections (0 = unlimited) |
| `--drain-timeout` | `30s` | on SIGTERM, time to close charge point connections |
| `--command-timeout` | `30s` | timeout of a CSMS-initiated command |
| `--boot-interval` | `300` | `interval` of BootNotification answers |
| `--max-active-transactions` | `100000` | active transactions kept over all charge points (0 = unlimited); beyond it the least recently updated one is ended with `stoppedReason` `Evicted` |
| `--schema` | `strict` | validation of charge point messages: `strict`, `tolerant`, `lenient`, `off` |
| `--id-token-statuses` | empty | `token=status` list answered instead of `Accepted`, see "Answers to the charge point" |
| `--id-token-groups` | empty | `token=group` list answered as `parentIdTag` / `groupIdToken`, see "Answers to the charge point" |
| `--id-token-evses` | empty | `token=evses` list restricting tokens to EVSEs (2.x), see "Answers to the charge point" |
| `--data-transfer-vendors` | empty | vendorIds (and messageIds) whose DataTransfer is `Accepted`, see "Answers to the charge point" |
| `--tariff-per-kwh` | empty | price per kWh for `totalCost` in 2.x TransactionEvent `Ended` answers, see "Answers to the charge point" |
| `--boot-statuses` | empty | `cpId=Pending[:N]` / `cpId=Rejected[:N]` BootNotification answers, see "Answers to the charge point" |
| `--trace-output` | empty | every frame of every charge point, both directions, as Open OCPP Trace v1.1 JSONL ([trace-recording.md](trace-recording.md)); the legacy `--record` format is unchanged |
| `--record` | `false` | NDJSON frame lines on stdout (format of the legacy mode) |
| `--announce` | `false` | `E2E_CSMS_PORTS {"ocpp":N,"http":N}` as the first stdout line |

Without `--record` and `--announce` stdout stays empty; logs always go to stderr.
`--record` writes the line before the CALL is answered; with
`--inbound-concurrency 1` its `seq` is the receive order over all connections, as in
the legacy mode (otherwise only per-connection order is likely, not guaranteed).
`--record-frames` records every frame in wire order instead (see "Message log").

### Authentication

`--basic-auth-file` lists one charge point per line, `cpId:secret`, where the secret
is the password in clear or its bcrypt hash (`$2a$`, `$2b$`, `$2y$`); blank lines and
`#` comments are ignored; the id ends at the first colon. A charge point not in the
file, without credentials or with a wrong password is refused with 401 before the
WebSocket upgrade (OCPP security profiles 1 and 2). By default only the password is
checked, so any username is accepted; `--basic-auth-strict-username` also requires
the username to be the charge point identity, as 2.0.1 Part 2 A00.FR.204 and
A00.FR.207 specify, and refuses another username with 401.

```
# chargers.txt
CP1:correct horse battery staple
CP2:$2b$10$Vb6...
```

`--tls-client-ca` makes the TLS handshake require a client certificate from that CA
(profile 3); add `--mtls-match-cpid` to bind the certificate to the charge point id.
Basic Auth and the certificate check can be combined; both must pass.

### Answers to the charge point

Every action a charge point may send in its version is answered with a schema-valid
answer that accepts it, except where noted (DataTransfer, `--id-token-statuses`):

- BootNotification `Accepted` with `--boot-interval` and `currentTime` (see
  `--boot-statuses` below); Heartbeat `currentTime`.
- Authorize: `Accepted` (`idTagInfo` in 1.6, `idTokenInfo` in 2.x), see
  `--id-token-statuses` below.
- DataTransfer: `{"status":"UnknownVendorId"}` in all three versions. This CSMS
  implements no vendor, and the specification asks for that status when the recipient
  has no implementation for the vendorId (1.6 4.3; 2.0.1 and 2.1 P02, DataTransferStatusEnumType).
  `--data-transfer-vendors` below names vendors that are answered otherwise.
- SignCertificate, GetCertificateStatus, NotifyEVChargingNeeds,
  NotifyEVChargingSchedule, RequestBatterySwap, PullDynamicScheduleUpdate:
  `{"status":"Accepted"}`. Get15118EVCertificate: `Failed` (an EXI installation
  response cannot be produced). VatNumberValidation (2.1): `Accepted`, echoing `vatNumber`.
  GetCertificateChainStatus (2.1): every requested certificate `Good`, next update in
  24 h.
- Everything else (StatusNotification, MeterValues, firmware, diagnostics and log
  status, SecurityEventNotification, the 2.x Notify* family, ReportChargingProfiles,
  ClearedChargingLimit, ReservationStatusUpdate, ...): `{}`. The 2.1 SEND
  NotifyPeriodicEventStream is accepted (and recorded).

An action a charge point may not send gets a CALLERROR (a 2.1 SEND gets none):
`NotImplemented` when the OCPP version of the connection does not define the name at
all (a typo, or `StartTransaction` on a 2.x connection), `NotSupported` when it does
but charge points do not send it (`Reset` from a station). OCPP-J 1.6 4.2.3 and 2.0.1
Part 4 4.2.3 define the two codes.

#### `--id-token-statuses`

A comma-separated list `token=status` (environment `GOCPP_CSMS_ID_TOKEN_STATUSES`), for
example `TAG-INV=Invalid,TAG-EXP=Expired,TAG-BLK=Blocked`. Default empty: every token is
`Accepted`, as before. A listed token gets that status in

- Authorize: `idTagInfo.status` (1.6) or `idTokenInfo.status` (2.x),
- 1.6 StartTransaction: `idTagInfo.status`,
- 2.x TransactionEvent: `idTokenInfo.status`, only when the event carries an `idToken`.

Nothing else changes: an unlisted token gets exactly the answer it got without the
flag, and no field is added. StopTransaction keeps its `Accepted`.

Tokens match case-insensitively (OCPP id tokens are case-insensitive: 1.6 7.28, 2.0.1
2.28 IdTokenType); a token is everything before the last `=`, so it cannot contain a
comma. The status must be an authorization status of at least one version (`Accepted`, `Blocked`,
`ConcurrentTx`, `Expired`, `Invalid`, plus the 2.x values `NoCredit`,
`NotAllowedTypeEVSE`, `NotAtThisLocation`, `NotAtThisTime`, `Unknown`), spelled exactly.
Start-up fails (exit 2) on an entry without `=`, an empty entry or token, an unknown
status, or a token listed twice (ignoring case). The error names the entry number and
never logs tokens; the server does not log id tokens at info level.

1.6 knows only five of those statuses. On a 1.6 connection a status outside them (for
example `NoCredit`) is answered `Invalid`, the plain refusal, so the answer is always
schema-valid; 2.x connections get the status as listed.

A refused 1.6 StartTransaction is still answered with a `transactionId` (1.6 4.8: the
conf MUST contain the id and the status) and the transaction stays in the store as
usual. It is the station that stops it (1.6 3.5.4, `StopTransactionOnInvalidId`), and
its StopTransaction then pairs with the stored transaction. A 2.x TransactionEvent with
a refused token is likewise recorded as the event it is.

#### `--id-token-groups`

A comma-separated list `token=group` (environment `GOCPP_CSMS_ID_TOKEN_GROUPS`), for
example `TAG-A=FAMILY,TAG-B=FAMILY`. Default empty: no group is answered, as before.
A listed token gets its group wherever an `idTagInfo` or `idTokenInfo` is answered for it
(the same three places as `--id-token-statuses`):

- 1.6: `idTagInfo.parentIdTag` (1.6 3.10 Parent idTag),
- 2.x: `idTokenInfo.groupIdToken` = `{"idToken":"<group>","type":"Central"}` (type
  `Central` as 2.0.1 C09.FR.13 recommends).

The status is still `Accepted` or the one `--id-token-statuses` lists for the token, so a
group can be combined with a refusal (2.0.1 C09.FR.11: a token of the same group that is
not `Accepted` must not stop the transaction). Tokens match case-insensitively, as in
`--id-token-statuses`; the group is answered as written. A group is 1 to 36 characters
(2.0.1 IdTokenType.idToken); on a 1.6 connection a group longer than 20 characters (the
1.6 IdToken length) is left out so the answer stays schema-valid. Start-up fails (exit 2)
on an entry without `=`, an empty entry, token or group, a longer group, or a token
listed twice.

With it a client can check the CSMS side of 2.0.1 C01.FR.06, C09.FR.02, C09.FR.09 and
C09.FR.12 (the answer carries the token's group) and drive the station side of C09 and of
1.6 3.10 (stop a transaction with another token of the same group).

#### `--id-token-evses`

A comma-separated list `token=evses` (environment `GOCPP_CSMS_ID_TOKEN_EVSES`), `evses`
being EVSE ids joined by `+` or the word `none`, for example
`TAG-E1=1,TAG-E12=1+2,TAG-NONE=none`. Default empty: every token is allowed on every EVSE
and no `evseId` is answered, as before. On 2.0.1 and 2.1 connections, wherever an
`idTokenInfo` is answered for a listed token (Authorize, TransactionEvent with an
`idToken`):

- EVSE ids: `idTokenInfo.evseId` is that list, in the order given (2.0.1 C01.FR.20); the
  status is unchanged.
- `none`: status `NotAtThisLocation` and no `evseId` (2.0.1 C01.FR.22).
- Unlisted: no `evseId` (2.0.1 C01.FR.19, allowed on any EVSE).

A status `--id-token-statuses` lists for the same token wins over `NotAtThisLocation`.
2.0.1 C01.FR.18 (valid token, but not for the type of EVSE the station has) is answered
with `--id-token-statuses TAG=NotAllowedTypeEVSE`. 1.6 has no EVSE restriction in
`idTagInfo`: 1.6 connections ignore this list. Tokens match case-insensitively; EVSE ids
are integers of at least 1 (EVSE 0 is the whole station). Start-up fails (exit 2) on an
entry without `=`, an empty entry or token, a value that is neither `none` nor ids, an id
listed twice, or a token listed twice.

With it a client can check the CSMS side of 2.0.1 C01.FR.19, C01.FR.20 and C01.FR.22, and
drive the station side of C01.FR.21 (charging only on the EVSEs in the answer).

#### `--data-transfer-vendors`

A comma-separated list of vendorIds, each optionally followed by `=` and messageIds
joined by `+` (environment `GOCPP_CSMS_DATA_TRANSFER_VENDORS`), for example
`com.example,org.acme=Ping+Status`. Default empty: every DataTransfer is answered
`UnknownVendorId`, as before. A DataTransfer from a charge point is answered

- `UnknownVendorId` when its `vendorId` is not listed (2.0.1 P02.FR.06, 1.6 4.3),
- `Accepted` when the vendor is listed without messageIds (any or no `messageId`),
- `Accepted` when the vendor is listed with messageIds and the request's `messageId` is
  one of them,
- `UnknownMessageId` when the vendor is listed with messageIds and the request's
  `messageId` is another one or absent (2.0.1 P02.FR.07, 1.6 4.3 "messageId mismatch (if
  used)").

No `data` is answered. On 1.6 connections ids are compared case-insensitively (vendorId is
a CiString255Type, messageId a CiString50Type); on 2.x exactly (string). Start-up fails
(exit 2) on an empty entry, an empty or too long vendorId (255) or messageId (50), or two
vendorIds or two messageIds of one vendor that differ only in case.

With it a client can tell the two refusals apart: it can check the CSMS side of 2.0.1
P02.FR.06 and P02.FR.07 (and 1.6 4.3) for its own DataTransfer messages.

#### `--boot-statuses`

A comma-separated list `cpId=Pending` or `cpId=Rejected`, each optionally followed by `:N`
(environment `GOCPP_CSMS_BOOT_STATUSES`), for example `CP1=Pending:1,CP2=Rejected`.
Default empty: every BootNotification is `Accepted`, as before. A listed charge point
(id matched exactly) gets that status, with `--boot-interval` and `currentTime`, in its
BootNotification answers: in every one, or with `:N` in the first N (counted per charge
point id since the process started), after which it is `Accepted`. `CP1=Pending:1` is
the "Pending first, Accepted on the next boot" precondition of the 2.0.1 Pending test
cases.

After a listed 2.0.1 / 2.1 charge point was answered `Pending` or `Rejected`, and until a
later BootNotification of it is answered `Accepted`, every CALL from it other than
BootNotification gets the CALLERROR `SecurityError` (2.0.1 B02.FR.09 for Pending,
B03.FR.07 for Rejected). While `Pending` the exception of B02.FR.09 applies: a message the
CSMS triggered is answered as usual. Triggered means: after a TriggerMessage was sent to
the charge point (through `POST /command` or an extension), the `requestedMessage` action
(`SignCertificate` for the `Sign...Certificate` values); after a GetBaseReport or
GetReport, NotifyReport. These stay allowed until the next BootNotification. A trigger
counts once its frame is written, so a station that answers within microseconds could in
theory race it. A 2.1 SEND gets no CALLERROR (it has no answer). Nothing is closed while
Pending (B02.FR.06).

The CSMS itself initiates nothing towards a Pending or Rejected charge point, but the
control API sends what it is asked to, so a test can still drive a station or check its
side (2.0.1 B02.FR.01, B02.FR.05, B03.FR.08, the TriggerMessage of the Pending/Rejected
test cases).

1.6 connections get the Pending or Rejected answer (1.6 4.2), but their other CALLs are
answered as usual: 1.6 4.2 forbids the Charge Point to send them and defines no Central
System answer for when it does.

With `--controller-boot-policy` (controller profile) also set, a charge point the boot
policy does not know gets the controller's `Pending`, which `--boot-statuses` neither
changes nor gates; a known one gets the normal answer, `--boot-statuses` included.
Start-up fails (exit 2) on an entry without `=`, an
empty entry or id, a status other than `Pending` or `Rejected` (spelled exactly), a count
below 1, or an id listed twice.

With it a client can check the CSMS side of 2.0.1 B02.FR.09 and B03.FR.07, and drive the
station side of B02 and B03 (interval and retry B02.FR.04, B02.FR.08, B03.FR.02,
B03.FR.06) and of 1.6 4.2.

Transactions are tracked per charge point and connector:

- 1.6 StartTransaction gets a `transactionId` from a process-wide counter (1, 2, ...)
  and `idTagInfo` `Accepted`; a transaction still open on the same connector is ended
  (`Replaced`). StopTransaction ends it (`idTagInfo` `Accepted` when the request
  carries an `idTag`, otherwise `{}`). MeterValues with a `transactionId` mark it
  updated.
- 2.x TransactionEvent `Started`/`Updated`/`Ended` creates, updates and ends the
  transaction with the charge point's `transactionInfo` (id, charging state, stopped
  reason, `seqNo`, EVSE and connector, energy register); the answer carries
  `idTokenInfo` `Accepted` when the event has an `idToken`, otherwise `{}`.

#### `--tariff-per-kwh`

A price per kWh (environment `GOCPP_CSMS_TARIFF_PER_KWH`), for example `0.25`, or `0` for
free transactions. Default empty: no `totalCost` is answered, as before. When set, the
answer to a 2.0.1 / 2.1 TransactionEvent `Ended` carries `totalCost` (2.0.1 I03.FR.02):

- price `0`: `totalCost` `0.00` (2.0.1 I03.FR.04: a free transaction is 0.00, an
  omitted totalCost does not mean free), with or without meter values;
- any other price: the energy between the first and the last
  `Energy.Active.Import.Register` reading the store has for the transaction (`meterStart`
  and `meterStop` in `GET /transactions`) in kWh times the price, rounded to two decimals
  and written with two decimals (`3.70`). Without both readings (or with a last reading
  below the first) the cost is not known and `totalCost` is left out.

`Started` and `Updated` answers get no `totalCost` (no running cost; the 2.0.1 schema
allows the field only once charging has ended). 1.6 has no `totalCost`: 1.6 answers are
unchanged. The value is in whatever currency the station is configured with
(`Currency`); this CSMS does not set it. Start-up fails (exit 2) on a value that is not a
finite number of at least 0.

With it a client can check the CSMS side of 2.0.1 I03.FR.02 and I03.FR.04, and drive the
station side of I03.FR.03 (display the total cost).

### Control API

The control API has no authentication of its own unless `--control-token` is set (see
"Hosted test CSMS"): keep `--control-addr` on loopback (the default) or behind something
that authenticates. Same envelope as the legacy
mode, plus `errorCode` (the OCPP error code when the
charge point answered with a CALLERROR).

- `GET /healthz` - `{"ok":true}` while the process runs.
- `GET /readyz` - `ok` (200), or 503 while draining or shutting down.
- `GET /metrics` - Prometheus: gocpp's connection, call, schema and session metrics
  plus Go and process metrics.
- `POST /command` - any CALL the CSMS may send in the charge point's negotiated
  version, with the request as `payload`:

  ```json
  {"cpId":"CP1","action":"SetChargingProfile","payload":{"connectorId":1,"csChargingProfiles":{...}}}
  ```

  The legacy flat shape (request fields next to `cpId` and `action`) is accepted too.
  The payload is validated against the version's request schema before it is sent.
  400: bad JSON, missing `cpId`/`action`, `payload` mixed with other fields, an action
  the CSMS cannot send in that version (`unsupported 1.6 action "X"`), a payload that
  does not match the schema; 404: not connected; 200 `{"ok":true,"result":<answer>}`;
  200 `{"ok":false,"error":..,"errorCode":..}` for a CALLERROR, or `ok:false` without
  `errorCode` for a timeout or a dropped connection.
- `GET /connections` - `[{"cpId","version","subprotocol","remoteAddr"}]`.
- `GET /transactions[?cpId=X][&active=true]` - the transaction store (active ones, at
  most `--max-active-transactions`, and the last 1000 ended ones), ordered by creation.

### Shutdown

SIGTERM or SIGINT starts a drain: new upgrades are refused with 503 and `Retry-After`,
`/readyz` fails, and the open connections are closed (WebSocket close code 1012)
spread over `--drain-timeout`; then both listeners stop, stdout is flushed and the
process exits 0.

## Controller profile

The controller profile lets serve mode drive a charge point the way a home or fleet
energy-management controller does, over OCPP 1.6 and 2.0.1/2.1: it keeps a state model
of every charge point and connector, configures the charge point after boot, sets
charging limits and can start transactions. It is specified from the OCPP behaviour
only and is opt-in: without any of the flags below, nothing is registered and the
answers on the wire are those of plain serve mode. Any of `--controller`,
`--controller-setup`, `--controller-watchdog`, `--controller-remote-start-idtag`,
`--controller-boot-policy`, `--controller-faults` or `--controller-trigger-boot-after`
enables the state model and the REST endpoints.

### State model

Fed by every handled CALL (the inbound observer), per charge point:

- Boot data (vendor, model, serial number, firmware, reason, the answer status). A
  BootNotification is a reboot: the running transactions end (`Reboot`) and the
  connectors' status clocks restart.
- Per connector (1.6 connector id, 2.x EVSE id; 0 = the charge point): status and
  error code with their timestamp. A status older than the stored one is ignored; a
  report without a timestamp counts as received now. `Available` clears a stale
  transaction.
- Last measurements per measurand and phase, scaled to the base unit (`kWh` -> `Wh`,
  `kW` -> `W`, `mA` -> `A`; 2.x `unitOfMeasure.multiplier` applied). Values with an
  older timestamp than the stored one are dropped.
- The running transaction: from StartTransaction (1.6) or TransactionEvent (2.x);
  recovered from the `transactionId` of 1.6 MeterValues when unknown; cleared by
  StopTransaction, `Ended` and a reboot.
- Last seen, capabilities learned by the setup (rate unit, maximum stack level, phase
  switching, accepted measurands), the configuration read, the limits applied through
  the helper and the setup report.

| Endpoint | |
| --- | --- |
| `GET /chargepoints` | every charge point seen or connected |
| `GET /chargepoints/{id}` | one charge point; 404 when unknown |

### Setup after boot (`--controller-setup`)

After an Accepted BootNotification (and once its answer was sent), in a background
task; a failed step is recorded in the setup report (`setup` of the station) and does
not stop the sequence.

1.6: ChangeAvailability(0, Operative) (skip with `--controller-setup-skip-availability`);
GetConfiguration for all keys, falling back to an explicit key list when that fails;
capabilities from `ChargeProfileMaxStackLevel`,
`ChargingScheduleAllowedChargingRateUnit` (`Power`/`W` only = watts, otherwise amps),
`ConnectorSwitch3to1PhaseSupported` / `ACPhaseSwitchingSupported`,
`SupportedFeatureProfiles`; measurand detection by ChangeConfiguration of
`MeterValuesSampledData` with one candidate at a time (`--controller-measurands`, a
comma separated list or `-name` to drop one from the default
`Power.Active.Import,Energy.Active.Import.Register,Current.Import,Voltage,Current.Offered,Power.Offered,SoC`),
the accepted ones cut to `MeterValuesSampledDataMaxLength` and set as one list (not
when the key is read-only); `MeterValueSampleInterval` (`--controller-meter-interval`),
`WebSocketPingInterval` (`--controller-ping-interval`, 0 = leave); TriggerMessage
StatusNotification and MeterValues for every connector (`NumberOfConnectors`) unless
the feature profiles lack RemoteTrigger.

2.x: ChangeAvailability (whole station); GetVariables of the SampledDataCtrlr,
OCPPCommCtrlr and SmartChargingCtrlr variables the helper needs (`RateUnit`,
`ProfileStackLevel`, `ACPhaseSwitchingSupported`); measurand detection with
SetVariables of `SampledDataCtrlr.TxUpdatedMeasurands`; `TxUpdatedInterval`,
`OCPPCommCtrlr.WebSocketPingInterval`; TriggerMessage StatusNotification and
MeterValues.

`--controller-trigger-boot-after D` sends TriggerMessage(BootNotification) to a charge
point that has not booted D after connecting. The meter watchdog
(`--controller-watchdog N`) sends TriggerMessage(MeterValues) for a connector with a
running transaction that sent no meter values for N meter intervals, then waits another
N intervals.

### Charging limits

`POST /chargepoints/{id}/limit`

```json
{"connectorId": 1, "amps": 16, "phases": 3, "purpose": "default", "stackLevel": 2, "relative": false, "profileId": 1}
```

Exactly one of `amps` and `watts` (0 pauses charging). It becomes a single-period
SetChargingProfile (period start 0), in the charge point's unit: a limit given in the
other unit is converted with `--controller-nominal-voltage` (default 230) and `phases`
(default 3; `phases` is also sent as `numberPhases`, which is how 1p/3p switching is
done). Values are truncated to 0.1. `purpose`: `default` (TxDefaultProfile, the
default), `tx` (TxProfile with the connector's running transaction; 409 without one)
or `max` (ChargePointMaxProfile in 1.6, ChargingStationMaxProfile in 2.x). The
profile is Absolute with a schedule starting one minute ago, or Relative with
`relative`. `stackLevel` defaults to the charge point's maximum when known, else 0;
the profile id to `--controller-profile-id` (default 1), so a new limit replaces the
previous one. 1.6 sends `connectorId` + `csChargingProfiles`, 2.x `evseId` +
`chargingProfile` (with `chargingSchedule` as an array). The answer is
`{"ok":true,"result":{"limit":...,"request":...,"response":...}}`; a charge point
answer other than `Accepted` gives `ok:false`.

`DELETE /chargepoints/{id}/limit[?connectorId=&purpose=&stackLevel=]` sends
ClearChargingProfile for those criteria (without any: the helper's profile id).
`GET /chargepoints/{id}/schedule[?connectorId=&duration=60&unit=A|W]` sends
GetCompositeSchedule and returns the charge point's answer.

### Policies

- Remote start (`--controller-remote-start-idtag TAG`): when a connector turns
  `Preparing` (1.6) or `Occupied` (2.x) and has no transaction, send
  RemoteStartTransaction / RequestStartTransaction with that id tag. Never stops a
  transaction.
- Boot policy (`--controller-boot-policy`): answer BootNotification `Pending` (interval
  `--controller-boot-pending-interval`, default 30 s) for every charge point not in
  `--controller-known-cps` (comma separated). Known ones get the normal answer.
  With `--controller-known-from-registry` (needs `--hosted`) a charge point that is
  registered in the hosted registry at the time of its BootNotification is known too, so
  registrations added or deleted through `/registrations` take effect at once. Without
  the flag only `--controller-known-cps` counts. The flag is refused at start without
  `--controller-boot-policy` or without `--hosted`.
- Lenient parsing: `--lenient-empty-numbers`, `--lenient-missing-charging-rate-unit`,
  `--lenient-vendor-measurands` and `--lenient-time-location ZONE` map to the library's
  lenient options and switch the schema mode to lenient (they win over `--schema`);
  `--compat-preset` applies the library's drop-in compatibility preset first.

### Fault injection (`--controller-faults`)

Faults are changes to the answers the CSMS gives to charge point CALLs, set at runtime:

```sh
curl -X PUT localhost:8081/faults -d '{"rules":[
  {"action":"Heartbeat","kind":"latency","delay":"2s"},
  {"action":"Authorize","cpId":"CP1","kind":"error","errorCode":"InternalError","description":"boom","count":3},
  {"action":"DataTransfer","kind":"ignore"}]}'
```

`PUT` replaces all rules, `GET /faults` lists them, `DELETE /faults` removes them. A rule
matches an `action` (empty or `*` = any) and optionally a `cpId`; the first match
applies; `count` limits it to that many CALLs. Kinds: `latency` (answer after `delay`),
`error` (CALLERROR with `errorCode`), `ignore` (never answered: the CALL is held until
the connection ends, at most ten minutes; the state model does not see it). Duplicate
responses are not supported: the library has no way to write a frame twice, and a
`duplicate` rule is refused with 400.

## Hosted test CSMS

Serve mode can run as a shared test CSMS that real or simulated chargers dial into:
a message log of every frame, open or private instance modes, a charge point
registry with per-charge-point passwords and a bearer token for the control API.
Every part is off by default; without these flags the wire bytes and stdout are
those of plain serve mode.

```sh
GOCPP_CSMS_CONTROL_TOKEN=$(openssl rand -hex 24) gocpp-csms serve \
  --ocpp-addr :8080 --control-addr :8081 \
  --hosted --hosted-mode private --hosted-state-file /var/lib/gocpp-csms/state.json \
  --hosted-public-url wss://csms.example.com/ocpp/ --hosted-connection-limit 50 \
  --message-log --message-log-file /var/log/gocpp-csms/frames.jsonl
```

### Flags

| Flag | Default | Meaning |
|---|---|---|
| `--message-log` | `false` | keep every frame (both directions) in a ring buffer; serves `/messages` |
| `--message-log-size` | `10000` | entries kept by the ring buffer |
| `--message-log-file` | | also append every frame as one JSON line to this file (mode 0600) |
| `--record-frames` | `false` | with `--record`: stdout lines for every frame in wire order (see below) |
| `--hosted` | `false` | instance modes, connection limit and the registry API |
| `--hosted-mode` | | mode at start, `open` or `private`; empty = the persisted mode, else `open` |
| `--hosted-state-file` | | JSON file with the mode, instance id and registrations; empty = in memory |
| `--hosted-connection-limit` | `-1` | connected charge points before upgrades get 429 (`-1` none, `0` refuse all) |
| `--hosted-instance-path` | `false` | charge points dial `<path-prefix><instanceId>/<cpId>` |
| `--hosted-instance-id` | | the instance id; empty = the persisted one, else a generated random token |
| `--hosted-public-url` | | announced WebSocket base, path prefix included (`wss://host/ocpp/`) |
| `--control-token` | | require `Authorization: Bearer <token>` on the control API |

The `--hosted-*` flags need `--hosted`. Prefer `GOCPP_CSMS_CONTROL_TOKEN` over the
flag (command lines are visible to other users of the host). Without
`--hosted-public-url` the URLs are derived from `--ocpp-addr` and `--path-prefix`
(`ws://localhost:8080/ocpp/` for `:8080`); set it behind a proxy or TLS terminator.

### Message log

The log is fed by the server's frame observer, so it sees what crossed the WebSocket
in each connection's wire order, without serialising the handlers
(`--inbound-concurrency` is not needed): charge point CALLs including actions nobody
handles and invalid frames, the CSMS answers (CALLRESULT, CALLERROR), CSMS-initiated
calls and their answers, and the 2.1 CALLRESULTERROR and SEND frames. `seq` counts the
frames from 1 over all connections; per connection it follows the wire order, with one
exception: an outbound frame is logged once its write returns, so an answer that
arrives before that is logged before the CALL it answers, and then carries no `action`.

```json
{"seq":7,"time":"2026-11-25T10:00:00.123Z","cpId":"CP1","version":"1.6","direction":"in",
 "type":"CALLERROR","msgId":"42","action":"Reset","errorCode":"NotSupported","errorDescription":"..."}
```

`direction` is `in` (charge point to CSMS) or `out`; `type` is `CALL`, `CALLRESULT`,
`CALLERROR`, `CALLRESULTERROR` or `SEND`; `action` of an answer is the action of the
CALL it answers; `payload` (CALL, CALLRESULT, SEND), `errorCode`, `errorDescription`
and `errorDetails` (errors) follow the frame; a frame that is not an OCPP-J array is
kept as text in `raw`; `writeError` marks an outbound frame that failed to be written.
Credentials are masked as `***`: the 1.6 `AuthorizationKey` (ChangeConfiguration,
and its value in a GetConfiguration answer); the 2.x secret variables
`BasicAuthPassword`, `VpnPassword`, `VpnKey`, `ApnPassword` and `SimPin` in
SetVariables, GetVariables answers and NotifyReport; and the SetNetworkProfile
`connectionData` fields `basicAuthPassword` (2.1), `vpn.password`, `vpn.key`,
`apn.apnPassword` and `apn.simPin`. A signed 2.1 frame (`<Action>-Signed`) of one
of these actions has its whole payload replaced by `"***"`. HTTP headers
(Authorization included) are never logged.

- `GET /messages?cp=&action=&direction=&since=&limit=` - matching entries, oldest
  first. `since` is a `seq` (entries after it) or an RFC 3339 time (entries at or after
  it). With `since` the first `limit` entries after it are returned (page forward with
  the last `seq`), without it the most recent `limit`. `limit` defaults to 100 and is
  capped at `--message-log-size`.
- `GET /messages/stream?cp=&action=&direction=&since=` - server-sent events: one
  `message` event per matching entry, the `seq` as event id, a comment line every 15 s.
  With `since` (or a `Last-Event-ID` header, as on an automatic reconnect) the stored
  entries after it are sent first, then live ones, without gaps or repeats. A client
  that falls more than 1024 entries behind is disconnected and should reconnect with
  `Last-Event-ID`.
- `DELETE /messages` - empties the buffer, `{"deleted":N}` (`seq` keeps counting).

`--message-log-file` writes the same JSON lines (unbuffered, appended).
`--record-frames` (needs `--record`) switches the stdout recorder from "one line per
handled CALL" to one line per frame, from the same observer: the `--record` fields
first (`seq`, `cpId`, `action`, `payload`), then `direction`, `type`, `msgId` and the
error fields; `seq` then counts frames in wire order. Without `--record-frames`,
`--record` lines are unchanged.

### Instance modes

- **open** (default): any charge point id connects. Authentication is that of plain
  serve mode: `--basic-auth-file` and `--mtls-match-cpid` apply when set, otherwise
  nothing is checked. Registering is refused (409).
- **private**: only registered charge points connect, each with HTTP Basic Auth and
  the password the CSMS generated for it (32 characters, within the 16 to 40 OCPP
  allows; only its bcrypt hash is stored). An unregistered id is refused with 401,
  unless `--basic-auth-file` lists it: such static entries keep working through the
  file, and a registration wins over a static entry of the same id. Any username is
  accepted with the right password unless `--basic-auth-strict-username` is set, which
  requires the charge point id.
  `--mtls-match-cpid` still applies to registered charge points.

Registrations are kept in open mode and apply again after switching back to private.
Switching modes and deleting a registration are configuration only: a live session
is not dropped, the rule applies from the charge point's next connection.

`--hosted-connection-limit N` refuses an upgrade once N charge points are connected
(or being connected) with **429** and `Retry-After: 30`, before authentication; an id
that is already connected replaces its session without needing a slot.
(`--max-connections` stays the hard process cap, answered with 503.)

`--hosted-instance-path` puts an instance id in the URL:
`ws://host/ocpp/<instanceId>/<cpId>`. Any other path is refused (400). The id is a
random 32-character token unless `--hosted-instance-id` gives one; it is persisted in
the state file. In open mode it is the only thing between the internet and the
instance: treat it like a password.

### Registry API

On the control listener, same envelope as the other endpoints:

- `GET /instance` - `{"mode","instanceId","connectionLimit","activeConnections",
  "registrations","wsBaseUrl"}`; `connectionLimit` is `null` without a limit,
  `instanceId` only with `--hosted-instance-path`.
- `PUT /instance/mode` `{"mode":"open"|"private"}` - switch (persisted); answers
  `GET /instance`. 400 for another mode.
- `POST /instance/clear` - delete every registration, keep mode and instance id;
  `{"deleted":N}`.
- `POST /registrations` `{"cpId","displayName"}` - 201
  `{"cpId","displayName","wsUrl","password"}`. The password is shown this once. 409 in
  open mode or for a registered id; 400 without `displayName` or for an id that is
  empty, longer than 48 characters or contains `/`, `:` or spaces.
- `GET /registrations` - `[{"cpId","displayName","wsUrl","createdAt",
  "passwordChangedAt","connected"}]`, sorted by id (never a password or hash).
- `DELETE /registrations/{cpId}` - `{"cpId"}`; 404 if not registered.
- `POST /registrations/{cpId}/password` - a new password, same answer as
  the registration; the old one stops working at once. 404 if not registered.

With `--hosted-state-file` every change is written to the file (mode 0600) through a
temporary file and a rename before it is answered, so a crash leaves the old or the
new state; the state survives restarts. Without it the registry lives in memory.

### Control API token

`--control-token` (or `GOCPP_CSMS_CONTROL_TOKEN`) requires
`Authorization: Bearer <token>` on every control endpoint, `/metrics` and the
registry included, except `/healthz` and `/readyz` (probes); a missing or wrong token
gets 401. The comparison is constant-time. Without it the control API is
unauthenticated, as before: keep `--control-addr` on loopback then.

## Architecture

```
cmd/gocpp-csms/
  main.go                  mode switch: "serve" -> internal/server, otherwise internal/legacy
  ext_<name>.go            one file per serve-mode extension (init appends to serveExtensions)
  legacy_contract_test.go  the frozen legacy contract (runs the real binary)
  serve_test.go            serve mode as a process
  internal/
    legacy/    legacy e2e mode (frozen): typed handlers, /behavior, /sequence, offline gate
    recorder/  NDJSON frame lines and the ports sentinel (shared, format frozen)
    config/    serve flags, GOCPP_CSMS_* env defaults, Binder for extension flags
    server/    serve wiring: listeners, TLS, auth, metrics, health, drain; Extension, Hooks, Runtime
    actions/   per-version action sets by direction (from the generated handler interfaces), schema registry
    inbound/   answers to charge point CALLs (accept-all defaults), Override / Observe
    dispatch/  CSMS->CP commands: schema validation + CallRaw, POST /command
    txn/       transaction store (1.6 ids, 2.x transactionInfo)
    authn/     Basic Auth file, client certificate check, authenticator composition
    httpapi/   control API envelope
    msglog/    message log: frame observer, ring buffer, /messages, SSE, JSONL file
    hosted/    hosted test CSMS: instance modes, connection limit, registry API, state file
    controlauth/ bearer token for the control API
    servertest/  test helper: a serve-mode server with extensions from flags
```

The legacy package is closed: nothing in serve mode imports it, and changes to it are
changes to the frozen contract. Serve-mode features build on the packages above
without editing them, through these extension points:

- **`server.Extension`** (`Name`, `Flags(*config.Binder)`, `Setup(*server.Hooks)`):
  an optional feature lives in its own `internal/<feature>` package and is compiled in
  by a file `cmd/gocpp-csms/ext_<feature>.go` whose `init` appends it to
  `serveExtensions`. Its flags are declared through the Binder (env defaults follow
  the same rule) and should default to "off".
- **`server.Hooks`** (during `Setup`):
  - `Inbound.Use(middleware)` wraps every answer (fault injection);
  - `Inbound.Override(version, action, responder)` replaces one answer
    (`Inbound.Default` gives the built-in one to wrap); `Inbound.Observe(fn)` sees every
    handled CALL with its answer.
  - `FrameObserver(fn)` - raw frames in both directions, fan-out (gocpp takes a single
    observer; the server multiplexes).
  - `OnConnect(fn)` / `OnDisconnect(fn)` - fan-out as well.
  - `Handle(pattern, handler)` - control API routes (`http.ServeMux` patterns, e.g.
    `GET /chargepoints/{id}`).
  - `SetAuthenticator(a)` / `Authenticator()` - replace (or wrap) the static
    authenticator, `SetCPIDExtractor(fn)` - change how the id is read from the URL.
  - `CSMSOptions(...)` - any other `csms.Option`; `Metrics` - register Prometheus
    collectors; `Txns`, `Recorder` - shared state.
  - `WrapOCPP(fn)` - wrap the WebSocket upgrade handler (admission before the
    upgrade); `WrapControl(fn)` - wrap the whole control API (authentication).
  - `Inbound.SetRecorder(r)` - replace or disable (nil) the per-CALL recorder;
    `Recorder.RecordLine(fn)` writes a custom line with the shared `seq`.
  - `OnStart(fn(ctx, *Runtime))` - runs once listening; `Runtime` has the
    `csms.Server`, the `dispatch.Dispatcher` (send validated commands with
    `Dispatcher.Send`) and the stores; `ctx` ends at shutdown.

Planned extensions and where they attach:

- *Hosted test CSMS* (`msglog`, `hosted`, `controlauth`, registered from
  `ext_hosted.go`): `FrameObserver` for the message log, `Handle` for `/messages` and
  the registry API, `SetAuthenticator` for per-charge-point passwords and the modes,
  `SetCPIDExtractor` for the instance segment, `WrapOCPP` + `OnConnect`/`OnDisconnect`
  for the 429 connection limit, `WrapControl` for the control token.
- *Smart-charging controller profile* (per-connector state model): `Inbound.Observe`
  for StatusNotification, MeterValues, BootNotification and transactions,
  `Inbound.Override` for boot policies, `OnStart` + `Runtime.Dispatcher` for setup
  sequences and limits, `Handle` for `/chargepoints` and `Txns.EndAll` for reboots.
