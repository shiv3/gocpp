// Package inbound answers the CALLs charge points send to gocpp-csms in serve
// mode: every charge-point-initiated action of OCPP 1.6, 2.0.1 and 2.1 gets a
// schema-valid default answer that accepts it ("accept-all"), with real
// transaction semantics on top (see package txn).
//
// Extension points, for features layered on serve mode:
//
//   - Override replaces the answer of one action of one version; the
//     override may call Default to start from the built-in answer.
//   - Observe registers a function told about every handled CALL and SEND
//     with the answer that was sent (state models, message logs).
//
// Register both before the server starts serving.
package inbound

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/actions"
	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/config"
	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/recorder"
	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/txn"
	"github.com/shiv3/gocpp/core/codec"
	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/csms"
	v21msg "github.com/shiv3/gocpp/v21/messages"
	v21profiles "github.com/shiv3/gocpp/v21/profiles"
)

// Call is one inbound CALL (or 2.1 SEND) from a charge point.
type Call struct {
	// Conn is the charge point connection; nil in unit tests.
	Conn    *csms.Conn
	CPID    string
	Version ocppj.Version
	Action  string
	Payload json.RawMessage
	// Send is true for an unconfirmed 2.1 SEND (the answer is discarded).
	Send bool
}

// Responder produces the answer to a CALL. A returned *ocppj.CallError is
// sent as that CALLERROR.
type Responder func(ctx context.Context, call Call) (json.RawMessage, error)

// SetRecorder replaces the recorder that gets one line per handled CALL
// (nil disables it). Call it before the server starts (Extension.Setup).
func (h *Handler) SetRecorder(r *recorder.Recorder) { h.opts.Recorder = r }

// Observer is told about a handled CALL after its answer was produced (resp
// is nil for a SEND or when err is set).
type Observer func(ctx context.Context, call Call, resp json.RawMessage, err error)

// Options configure a Handler.
type Options struct {
	// Txns is the transaction store (required).
	Txns *txn.Store
	// Recorder, if set, gets one line per CALL before it is answered.
	Recorder *recorder.Recorder
	// IDTokenStatuses maps an id token, lower-cased, to the authorization
	// status answered for it in Authorize, StartTransaction (1.6) and
	// TransactionEvent (2.x). Tokens not listed are Accepted.
	IDTokenStatuses map[string]string
	// IDTokenGroups maps an id token, lower-cased, to its group id, answered
	// as parentIdTag (1.6) or groupIdToken (2.x) wherever idTagInfo or
	// idTokenInfo is answered for the token. Tokens not listed get none.
	IDTokenGroups map[string]string
	// IDTokenEVSEs maps an id token, lower-cased, to the EVSEs it may charge
	// on, answered as idTokenInfo.evseId on 2.x connections; an empty list
	// means no EVSE (status NotAtThisLocation). 1.6 answers ignore it.
	IDTokenEVSEs map[string][]int
	// DataTransferVendors maps a vendorId to the messageIds accepted for it
	// in DataTransfer (empty = every messageId); unlisted vendors are
	// answered UnknownVendorId.
	DataTransferVendors map[string][]string
	// TariffPerKWh, if set, makes the answer to a 2.x TransactionEvent Ended
	// carry totalCost (energy in kWh times this price, 0 = free).
	TariffPerKWh *float64
	// BootStatuses maps a charge point id to the BootNotification status
	// answered instead of Accepted (see boot.go).
	BootStatuses map[string]config.BootStatus
	// BootInterval is the interval of BootNotification answers (seconds).
	BootInterval int
	Logger       *slog.Logger
	// Now is the clock (time.Now if nil).
	Now func() time.Time
}

// Handler answers inbound CALLs.
type Handler struct {
	opts Options

	mu        sync.RWMutex
	overrides map[string]Responder // version|action
	observers []Observer
	wrappers  []Middleware

	bootMu sync.Mutex
	boot   map[string]*bootState // cpId -> state, only for BootStatuses ids
}

// Middleware wraps the answer of every action (an override or the default):
// it may delay, replace or fail the answer. Wrappers run in registration
// order, the first registered outermost.
type Middleware func(next Responder) Responder

// New returns a Handler.
func New(opts Options) *Handler {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.BootInterval < 1 {
		opts.BootInterval = 300
	}
	return &Handler{opts: opts, overrides: map[string]Responder{}, boot: map[string]*bootState{}}
}

// Override makes r answer action on connections of version v.
func (h *Handler) Override(v ocppj.Version, action string, r Responder) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.overrides[string(v)+"|"+action] = r
}

// Use registers a Middleware around every answer.
func (h *Handler) Use(m Middleware) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.wrappers = append(h.wrappers, m)
}

// Observe registers an observer.
func (h *Handler) Observe(o Observer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.observers = append(h.observers, o)
}

// Register installs the handler on srv: a catch-all for every CALL and a
// handler for the 2.1 SEND NotifyPeriodicEventStream.
func (h *Handler) Register(srv *csms.Server) error {
	csms.OnAny(srv, func(ctx context.Context, c *csms.Conn, action string, payload []byte) ([]byte, error) {
		return h.Handle(ctx, Call{Conn: c, CPID: c.ID(), Version: c.Version(), Action: action, Payload: payload})
	})
	return csms.OnSendVersion(srv, ocppj.V21, v21profiles.NotifyPeriodicEventStream, func(ctx context.Context, c *csms.Conn, req v21msg.NotifyPeriodicEventStream) error {
		payload, err := codec.Marshal(req)
		if err != nil {
			return err
		}
		_, err = h.Handle(ctx, Call{Conn: c, CPID: c.ID(), Version: c.Version(), Action: v21profiles.NotifyPeriodicEventStream.Action, Payload: payload, Send: true})
		return err
	})
}

// Handle records, answers and reports one inbound CALL.
func (h *Handler) Handle(ctx context.Context, call Call) (json.RawMessage, error) {
	known := actions.SentByCP(call.Version)
	if call.Send {
		if !known.HasSend(call.Action) {
			return nil, unknownAction(call, "SEND")
		}
	} else if !known.Has(call.Action) {
		return nil, unknownAction(call, "action")
	}
	if rec := h.opts.Recorder; rec != nil {
		if err := rec.Record(call.CPID, call.Action, call.Payload); err != nil {
			h.opts.Logger.ErrorContext(ctx, "record frame", "error", err)
		}
	}

	h.mu.RLock()
	r := h.overrides[string(call.Version)+"|"+call.Action]
	observers := h.observers
	wrappers := h.wrappers
	h.mu.RUnlock()

	var (
		resp json.RawMessage
		err  error
	)
	if r == nil {
		r = h.Default
	}
	if err := h.bootGate(call); err != nil {
		r = func(context.Context, Call) (json.RawMessage, error) { return nil, err }
	}
	for i := len(wrappers) - 1; i >= 0; i-- {
		r = wrappers[i](r)
	}
	resp, err = r(ctx, call)
	if call.Send {
		resp = nil
	}
	for _, o := range observers {
		o(ctx, call, resp, err)
	}
	return resp, err
}

// unknownAction is the error for an action a charge point may not send:
// NotImplemented when the OCPP version does not define the name at all,
// NotSupported when it does (for example Reset sent by a station).
func unknownAction(call Call, kind string) error {
	if !actions.Defined(call.Version, call.Action) {
		return ocppj.NewCallError(ocppj.ErrorCodeNotImplemented, fmt.Sprintf("%s is not an OCPP %s action", call.Action, call.Version), nil)
	}
	return ocppj.NewCallError(ocppj.ErrorCodeNotSupported, fmt.Sprintf("%s is not a %s %s of a charge point", call.Action, call.Version, kind), nil)
}

// Default is the built-in accept-all answer, including the transaction store
// updates.
func (h *Handler) Default(ctx context.Context, call Call) (json.RawMessage, error) {
	if call.Send {
		return nil, nil
	}
	switch call.Action {
	case "BootNotification":
		return marshal(map[string]any{"currentTime": h.now(), "interval": h.opts.BootInterval, "status": h.bootStatus(call.CPID)})
	case "Heartbeat":
		return marshal(map[string]any{"currentTime": h.now()})
	case "DataTransfer":
		return h.dataTransfer(call)
	case "SignCertificate", "GetCertificateStatus", "NotifyEVChargingNeeds",
		"NotifyEVChargingSchedule", "RequestBatterySwap", "PullDynamicScheduleUpdate":
		return json.RawMessage(`{"status":"Accepted"}`), nil
	case "Get15118EVCertificate":
		// No EXI certificate installation response can be produced here, so
		// the request is answered as failed rather than accepted with an
		// empty response.
		return json.RawMessage(`{"status":"Failed","exiResponse":""}`), nil
	case "Authorize":
		return h.authorize(call)
	case "StartTransaction":
		return h.startTransaction16(call)
	case "StopTransaction":
		return h.stopTransaction16(call)
	case "MeterValues":
		if call.Version == ocppj.V16 {
			h.meterValues16(call)
		}
		return json.RawMessage(`{}`), nil
	case "TransactionEvent":
		return h.transactionEvent(call)
	case "VatNumberValidation":
		return h.vatNumberValidation(call)
	case "GetCertificateChainStatus":
		return h.certificateChainStatus(call)
	default:
		return json.RawMessage(`{}`), nil
	}
}

func (h *Handler) now() string {
	return h.opts.Now().UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

func marshal(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	return b, err
}

func decode(call Call, v any) error {
	if err := json.Unmarshal(call.Payload, v); err != nil {
		return ocppj.NewCallError(ocppj.ErrorCodeFormationViolation, fmt.Sprintf("decode %s: %v", call.Action, err), nil)
	}
	return nil
}

type startTransaction16 struct {
	ConnectorID int       `json:"connectorId"`
	IDTag       string    `json:"idTag"`
	MeterStart  float64   `json:"meterStart"`
	Timestamp   time.Time `json:"timestamp"`
}

func (h *Handler) startTransaction16(call Call) (json.RawMessage, error) {
	var req startTransaction16
	if err := decode(call, &req); err != nil {
		return nil, err
	}
	t := h.opts.Txns.Start16(call.CPID, req.ConnectorID, req.IDTag, req.MeterStart, req.Timestamp)
	id, _ := strconv.ParseInt(t.ID, 10, 64)
	// A refused idTag still gets a transactionId and the transaction stays in
	// the store: the station stops it itself with a StopTransaction that
	// refers to this id (1.6 4.8, 3.5.4).
	return marshal(map[string]any{"idTagInfo": h.idInfo(call, req.IDTag), "transactionId": id})
}

type stopTransaction16 struct {
	TransactionID int64     `json:"transactionId"`
	IDTag         string    `json:"idTag"`
	MeterStop     float64   `json:"meterStop"`
	Timestamp     time.Time `json:"timestamp"`
	Reason        string    `json:"reason"`
}

func (h *Handler) stopTransaction16(call Call) (json.RawMessage, error) {
	var req stopTransaction16
	if err := decode(call, &req); err != nil {
		return nil, err
	}
	if _, ok := h.opts.Txns.Stop16(call.CPID, req.TransactionID, req.MeterStop, req.Timestamp, req.Reason); !ok {
		h.opts.Logger.Warn("StopTransaction for an unknown transaction", "cp_id", call.CPID, "transaction_id", req.TransactionID)
	}
	if req.IDTag != "" {
		return json.RawMessage(`{"idTagInfo":{"status":"Accepted"}}`), nil
	}
	return json.RawMessage(`{}`), nil
}

func (h *Handler) meterValues16(call Call) {
	var req struct {
		TransactionID *int64 `json:"transactionId"`
	}
	if json.Unmarshal(call.Payload, &req) == nil && req.TransactionID != nil {
		h.opts.Txns.Touch16(call.CPID, *req.TransactionID)
	}
}

type transactionEvent struct {
	EventType       string    `json:"eventType"`
	Timestamp       time.Time `json:"timestamp"`
	SeqNo           *int64    `json:"seqNo"`
	TransactionInfo struct {
		TransactionID string `json:"transactionId"`
		ChargingState string `json:"chargingState"`
		StoppedReason string `json:"stoppedReason"`
	} `json:"transactionInfo"`
	IDToken *struct {
		IDToken string `json:"idToken"`
	} `json:"idToken"`
	EVSE *struct {
		ID          int `json:"id"`
		ConnectorID int `json:"connectorId"`
	} `json:"evse"`
	MeterValue []struct {
		SampledValue []struct {
			Value         flexNumber `json:"value"`
			Measurand     string     `json:"measurand"`
			UnitOfMeasure *struct {
				Unit       string `json:"unit"`
				Multiplier int    `json:"multiplier"`
			} `json:"unitOfMeasure"`
		} `json:"sampledValue"`
	} `json:"meterValue"`
}

func (h *Handler) transactionEvent(call Call) (json.RawMessage, error) {
	var req transactionEvent
	if err := decode(call, &req); err != nil {
		return nil, err
	}
	ev := txn.Event{
		Version:       string(call.Version),
		EventType:     req.EventType,
		TransactionID: req.TransactionInfo.TransactionID,
		Timestamp:     req.Timestamp,
		SeqNo:         req.SeqNo,
		ChargingState: req.TransactionInfo.ChargingState,
		StoppedReason: req.TransactionInfo.StoppedReason,
	}
	if req.EVSE != nil {
		ev.EVSEID, ev.ConnectorID = req.EVSE.ID, req.EVSE.ConnectorID
	}
	if req.IDToken != nil {
		ev.IDToken = req.IDToken.IDToken
	}
	for _, mv := range req.MeterValue {
		for _, sv := range mv.SampledValue {
			if sv.Measurand != "" && sv.Measurand != "Energy.Active.Import.Register" {
				continue
			}
			wh := float64(sv.Value)
			if u := sv.UnitOfMeasure; u != nil {
				if u.Unit == "kWh" {
					wh *= 1000
				}
				wh *= math.Pow10(u.Multiplier)
			}
			ev.Meter = &wh
		}
	}
	t := h.opts.Txns.Apply(call.CPID, ev)
	resp := map[string]any{}
	if req.IDToken != nil {
		resp["idTokenInfo"] = h.idTokenInfo(call, req.IDToken.IDToken)
	}
	if cost, ok := h.totalCost(req.EventType, t); ok {
		resp["totalCost"] = cost
	}
	if len(resp) == 0 {
		return json.RawMessage(`{}`), nil
	}
	return marshal(resp)
}

// totalCost is the final cost answered for an Ended transaction when
// --tariff-per-kwh is set (2.0.1 I03.FR.02): 0.00 for a free tariff
// (I03.FR.04), else the energy between the first and the last
// Energy.Active.Import.Register reading times the price, rounded to two
// decimals. Without both readings the cost is not known and nothing is
// answered. The schema allows totalCost only once charging has ended, so
// Started and Updated events get none.
func (h *Handler) totalCost(eventType string, t txn.Transaction) (json.Number, bool) {
	price := h.opts.TariffPerKWh
	if price == nil || eventType != "Ended" {
		return "", false
	}
	if *price == 0 {
		return "0.00", true
	}
	if t.MeterStart == nil || t.MeterStop == nil || *t.MeterStop < *t.MeterStart {
		return "", false
	}
	cost := (*t.MeterStop - *t.MeterStart) / 1000 * *price
	return json.Number(strconv.FormatFloat(math.Round(cost*100)/100, 'f', 2, 64)), true
}

// authorize answers Authorize with the status configured for the token.
func (h *Handler) authorize(call Call) (json.RawMessage, error) {
	if call.Version == ocppj.V16 {
		var req struct {
			IDTag string `json:"idTag"`
		}
		_ = json.Unmarshal(call.Payload, &req)
		return marshal(map[string]any{"idTagInfo": h.idInfo(call, req.IDTag)})
	}
	var req struct {
		IDToken struct {
			IDToken string `json:"idToken"`
		} `json:"idToken"`
	}
	_ = json.Unmarshal(call.Payload, &req)
	return marshal(map[string]any{"idTokenInfo": h.idTokenInfo(call, req.IDToken.IDToken)})
}

// idTokenInfo is the 2.x idTokenInfo answered for token: its status and, when
// --id-token-evses lists the token, the EVSEs it is allowed on (2.0.1
// C01.FR.20) or, for an empty list, status NotAtThisLocation without evseId
// (C01.FR.22). A status --id-token-statuses lists for the token wins; a
// group from --id-token-groups is kept (see idInfo).
func (h *Handler) idTokenInfo(call Call, token string) map[string]any {
	info := h.idInfo(call, token)
	key := strings.ToLower(token)
	evses, ok := h.opts.IDTokenEVSEs[key]
	if !ok {
		return info
	}
	if len(evses) > 0 {
		info["evseId"] = evses
	} else if _, listed := h.opts.IDTokenStatuses[key]; !listed {
		info["status"] = "NotAtThisLocation"
	}
	return info
}

// idInfo is the idTagInfo (1.6) or idTokenInfo (2.x) answered for token:
// its status and, when --id-token-groups lists the token, its group. The
// group is a groupIdToken of type Central in 2.x (C09.FR.13) and a
// parentIdTag in 1.6, where it is left out when longer than the 20
// characters an IdToken may have there.
func (h *Handler) idInfo(call Call, token string) map[string]any {
	info := map[string]any{"status": h.idStatus(call, token)}
	if group, ok := h.opts.IDTokenGroups[strings.ToLower(token)]; ok {
		if call.Version != ocppj.V16 {
			info["groupIdToken"] = map[string]string{"idToken": group, "type": "Central"}
		} else if len(group) <= maxIDTag16 {
			info["parentIdTag"] = group
		}
	}
	return info
}

// maxIDTag16 is the length of a 1.6 IdToken (CiString20Type).
const maxIDTag16 = 20

// dataTransfer answers DataTransfer: UnknownVendorId unless
// --data-transfer-vendors lists the vendorId (OCPP 1.6 4.3, 2.0.1 and 2.1
// P02.FR.06), then UnknownMessageId when the vendor has a messageId list
// without the request's messageId (P02.FR.07), else Accepted. 1.6 compares
// case-insensitively (CiString255Type, CiString50Type); 2.x exactly.
func (h *Handler) dataTransfer(call Call) (json.RawMessage, error) {
	if len(h.opts.DataTransferVendors) == 0 {
		return json.RawMessage(`{"status":"UnknownVendorId"}`), nil
	}
	var req struct {
		VendorID  string  `json:"vendorId"`
		MessageID *string `json:"messageId"`
	}
	_ = json.Unmarshal(call.Payload, &req)
	same := func(a, b string) bool { return a == b }
	if call.Version == ocppj.V16 {
		same = strings.EqualFold
	}
	for vendor, msgs := range h.opts.DataTransferVendors {
		if !same(vendor, req.VendorID) {
			continue
		}
		if len(msgs) == 0 {
			return json.RawMessage(`{"status":"Accepted"}`), nil
		}
		if req.MessageID != nil {
			for _, m := range msgs {
				if same(m, *req.MessageID) {
					return json.RawMessage(`{"status":"Accepted"}`), nil
				}
			}
		}
		return json.RawMessage(`{"status":"UnknownMessageId"}`), nil
	}
	return json.RawMessage(`{"status":"UnknownVendorId"}`), nil
}

// idStatus is the authorization status to answer for token: the configured
// one (matched case-insensitively, OCPP id tokens being case-insensitive), or
// Accepted. A status the connection's version does not define (1.6 has only
// Accepted, Blocked, Expired, Invalid and ConcurrentTx) is answered Invalid,
// the plain refusal, so the answer always validates against the schema.
func (h *Handler) idStatus(call Call, token string) string {
	status, ok := h.opts.IDTokenStatuses[strings.ToLower(token)]
	if !ok {
		return "Accepted"
	}
	if !actions.AuthStatusValid(call.Version, status) {
		return "Invalid"
	}
	return status
}

func (h *Handler) vatNumberValidation(call Call) (json.RawMessage, error) {
	var req struct {
		VATNumber string `json:"vatNumber"`
		EVSEID    *int   `json:"evseId,omitempty"`
	}
	if err := decode(call, &req); err != nil {
		return nil, err
	}
	resp := map[string]any{"vatNumber": req.VATNumber, "status": "Accepted"}
	if req.EVSEID != nil {
		resp["evseId"] = *req.EVSEID
	}
	return marshal(resp)
}

// certificateChainStatus answers every requested certificate as Good, valid
// for another day.
func (h *Handler) certificateChainStatus(call Call) (json.RawMessage, error) {
	var req struct {
		Requests []struct {
			Source              string          `json:"source"`
			CertificateHashData json.RawMessage `json:"certificateHashData"`
		} `json:"certificateStatusRequests"`
	}
	if err := decode(call, &req); err != nil {
		return nil, err
	}
	next := h.opts.Now().Add(24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z07:00")
	statuses := make([]map[string]any, 0, len(req.Requests))
	for _, r := range req.Requests {
		statuses = append(statuses, map[string]any{
			"source":              r.Source,
			"status":              "Good",
			"nextUpdate":          next,
			"certificateHashData": r.CertificateHashData,
		})
	}
	return marshal(map[string]any{"certificateStatus": statuses})
}

// flexNumber decodes a JSON number or a numeric string (lenient chargers);
// anything else decodes as 0 rather than failing the whole message.
type flexNumber float64

func (n *flexNumber) UnmarshalJSON(b []byte) error {
	var f float64
	if json.Unmarshal(b, &f) == nil {
		*n = flexNumber(f)
		return nil
	}
	var s string
	if json.Unmarshal(b, &s) == nil {
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			*n = flexNumber(f)
		}
	}
	return nil
}
