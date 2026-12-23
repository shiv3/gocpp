package inbound

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/actions"
	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/txn"
	"github.com/shiv3/gocpp/core/ocppj"
)

// samples are request payloads for the actions whose default answer depends
// on the request; every other action is answered from "{}".
var samples = map[string]string{
	"1.6|StartTransaction":          `{"connectorId":1,"idTag":"T","meterStart":0,"timestamp":"2026-01-01T00:00:00Z"}`,
	"1.6|StopTransaction":           `{"transactionId":1,"idTag":"T","meterStop":10,"timestamp":"2026-01-01T00:01:00Z"}`,
	"2.0.1|TransactionEvent":        `{"eventType":"Started","timestamp":"2026-01-01T00:00:00Z","triggerReason":"Authorized","seqNo":0,"transactionInfo":{"transactionId":"t1"},"idToken":{"idToken":"T","type":"ISO14443"}}`,
	"2.1|TransactionEvent":          `{"eventType":"Started","timestamp":"2026-01-01T00:00:00Z","triggerReason":"Authorized","seqNo":0,"transactionInfo":{"transactionId":"t1"},"idToken":{"idToken":"T","type":"ISO14443"}}`,
	"2.1|VatNumberValidation":       `{"vatNumber":"NL123","evseId":1}`,
	"2.1|GetCertificateChainStatus": `{"certificateStatusRequests":[{"source":"OCSP","urls":["http://ocsp.example"],"certificateHashData":{"hashAlgorithm":"SHA256","issuerNameHash":"a","issuerKeyHash":"b","serialNumber":"c"}}]}`,
}

// TestEveryActionHasASchemaValidDefault answers every charge-point-initiated
// CALL of every version and validates the answer against its schema.
func TestEveryActionHasASchemaValidDefault(t *testing.T) {
	reg, err := actions.Schemas()
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{Txns: txn.New()})
	for _, v := range actions.Versions {
		set := actions.SentByCP(v)
		if len(set.Calls) < 14 {
			t.Fatalf("%s: only %d charge point actions found: %v", v, len(set.Calls), set.Calls)
		}
		for _, action := range set.Calls {
			payload := samples[string(v)+"|"+action]
			if payload == "" {
				payload = `{}`
			}
			resp, err := h.Handle(context.Background(), Call{CPID: "CP1", Version: v, Action: action, Payload: json.RawMessage(payload)})
			if err != nil {
				t.Fatalf("%s %s: %v", v, action, err)
			}
			val, ok := reg.Lookup(string(v), action, "response")
			if !ok {
				t.Fatalf("%s %s: no response schema", v, action)
			}
			if err := val.Validate(resp); err != nil {
				t.Errorf("%s %s: default answer %s is not schema-valid: %v", v, action, resp, err)
			}
		}
	}
	if s := actions.SentByCP(ocppj.V21); !s.HasSend("NotifyPeriodicEventStream") {
		t.Fatalf("2.1 SENDs = %v", s.Sends)
	}
}

func TestUnknownActionAnswers(t *testing.T) {
	h := New(Options{Txns: txn.New()})
	for _, v := range actions.Versions {
		for _, c := range []struct {
			action string
			send   bool
			want   ocppj.ErrorCode
		}{
			// defined by the version, but not sent by a charge point
			{"Reset", false, ocppj.ErrorCodeNotSupported},
			{"RemoteStartTransaction", false, ocppj.ErrorCodeNotSupported},
			// not an action of the version at all
			{"Bogus", false, ocppj.ErrorCodeNotImplemented},
			{"bootnotification", false, ocppj.ErrorCodeNotImplemented},
			{"Bogus", true, ocppj.ErrorCodeNotImplemented},
		} {
			if c.action == "RemoteStartTransaction" && v != ocppj.V16 {
				continue // 2.x names it RequestStartTransaction
			}
			_, err := h.Handle(context.Background(), Call{Version: v, Action: c.action, Payload: json.RawMessage(`{}`), Send: c.send})
			var ce *ocppj.CallError
			if !errors.As(err, &ce) || ce.Code != c.want {
				t.Errorf("%s %s (send=%v): err %v, want %s", v, c.action, c.send, err, c.want)
			}
		}
	}
	for _, c := range []Call{
		{Version: ocppj.V201, Action: "StartTransaction"}, // a 1.6 name
		{Version: ocppj.V201, Action: "RequestStartTransaction"},
		{Version: ocppj.V21, Action: "NotifyPeriodicEventStream"}, // a SEND, sent as a CALL
		{Version: ocppj.V16, Action: "NotifyPeriodicEventStream", Send: true},
	} {
		want := ocppj.ErrorCodeNotSupported
		if !actions.Defined(c.Version, c.Action) {
			want = ocppj.ErrorCodeNotImplemented
		}
		c.Payload = json.RawMessage(`{}`)
		_, err := h.Handle(context.Background(), c)
		var ce *ocppj.CallError
		if !errors.As(err, &ce) || ce.Code != want {
			t.Errorf("%s %s: err %v, want %s", c.Version, c.Action, err, want)
		}
	}
	if actions.Defined(ocppj.V201, "StartTransaction") || !actions.Defined(ocppj.V201, "RequestStartTransaction") {
		t.Fatal("registry: StartTransaction is not a 2.0.1 action, RequestStartTransaction is")
	}
}

func TestDataTransferUnknownVendor(t *testing.T) {
	reg, err := actions.Schemas()
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{Txns: txn.New()})
	for _, v := range actions.Versions {
		resp, err := h.Handle(context.Background(), Call{Version: v, Action: "DataTransfer", Payload: json.RawMessage(`{"vendorId":"x"}`)})
		if err != nil || string(resp) != `{"status":"UnknownVendorId"}` {
			t.Fatalf("%s: %s, %v", v, resp, err)
		}
		val, _ := reg.Lookup(string(v), "DataTransfer", "response")
		if err := val.Validate(resp); err != nil {
			t.Errorf("%s: %v", v, err)
		}
		// SignCertificate keeps its Accepted answer.
		if resp, _ := h.Handle(context.Background(), Call{Version: v, Action: "SignCertificate", Payload: json.RawMessage(`{}`)}); string(resp) != `{"status":"Accepted"}` {
			t.Errorf("%s SignCertificate: %s", v, resp)
		}
	}
}

func TestIDTokenStatuses(t *testing.T) {
	reg, err := actions.Schemas()
	if err != nil {
		t.Fatal(err)
	}
	store := txn.New()
	h := New(Options{Txns: store, IDTokenStatuses: map[string]string{"tag-inv": "Invalid", "tag-nocredit": "NoCredit", "tag-blk": "Blocked"}})
	answer := func(v ocppj.Version, action, payload string) string {
		t.Helper()
		resp, err := h.Handle(context.Background(), Call{CPID: "CP1", Version: v, Action: action, Payload: json.RawMessage(payload)})
		if err != nil {
			t.Fatal(err)
		}
		val, _ := reg.Lookup(string(v), action, "response")
		if err := val.Validate(resp); err != nil {
			t.Errorf("%s %s: %s is not schema-valid: %v", v, action, resp, err)
		}
		return string(resp)
	}
	start := func(tag string) string {
		return `{"connectorId":1,"idTag":"` + tag + `","meterStart":0,"timestamp":"2026-01-01T00:00:00Z"}`
	}
	event := func(tag string) string {
		return `{"eventType":"Started","timestamp":"2026-01-01T00:00:00Z","triggerReason":"Authorized","seqNo":0,"transactionInfo":{"transactionId":"t-` + tag + `"},"idToken":{"idToken":"` + tag + `","type":"ISO14443"}}`
	}
	// 1.6: case-insensitive match, unlisted token Accepted, NoCredit (2.x only) becomes Invalid.
	for _, c := range []struct{ tag, want string }{{"TAG-INV", "Invalid"}, {"tag-inv", "Invalid"}, {"Tag-Blk", "Blocked"}, {"TAG-NOCREDIT", "Invalid"}, {"OTHER", "Accepted"}} {
		if got := answer(ocppj.V16, "Authorize", `{"idTag":"`+c.tag+`"}`); got != `{"idTagInfo":{"status":"`+c.want+`"}}` {
			t.Errorf("1.6 Authorize %s: %s", c.tag, got)
		}
	}
	if got := answer(ocppj.V16, "StartTransaction", start("Tag-Blk")); got != `{"idTagInfo":{"status":"Blocked"},"transactionId":1}` {
		t.Errorf("1.6 StartTransaction: %s", got)
	}
	// The refused transaction is still stored, so the station's StopTransaction pairs up.
	if tx, ok := store.Get("CP1", "1"); !ok || !tx.Active {
		t.Errorf("refused transaction not stored: %+v %v", tx, ok)
	}
	if got := answer(ocppj.V16, "StartTransaction", start("OTHER")); got != `{"idTagInfo":{"status":"Accepted"},"transactionId":2}` {
		t.Errorf("1.6 unlisted start: %s", got)
	}
	// 2.x: full enum.
	for _, v := range []ocppj.Version{ocppj.V201, ocppj.V21} {
		for _, c := range []struct{ tag, want string }{{"TAG-NOCREDIT", "NoCredit"}, {"tag-INV", "Invalid"}, {"OTHER", "Accepted"}} {
			if got := answer(v, "Authorize", `{"idToken":{"idToken":"`+c.tag+`","type":"ISO14443"}}`); got != `{"idTokenInfo":{"status":"`+c.want+`"}}` {
				t.Errorf("%s Authorize %s: %s", v, c.tag, got)
			}
			if got := answer(v, "TransactionEvent", event(c.tag)); got != `{"idTokenInfo":{"status":"`+c.want+`"}}` {
				t.Errorf("%s TransactionEvent %s: %s", v, c.tag, got)
			}
		}
		// No idToken: nothing is added.
		if got := answer(v, "TransactionEvent", `{"eventType":"Updated","timestamp":"2026-01-01T00:00:00Z","triggerReason":"MeterValuePeriodic","seqNo":1,"transactionInfo":{"transactionId":"t-OTHER"}}`); got != `{}` {
			t.Errorf("%s event without token: %s", v, got)
		}
	}
}

func TestTransactionSemantics16(t *testing.T) {
	store := txn.New()
	h := New(Options{Txns: store})
	call := func(action, payload string) string {
		t.Helper()
		resp, err := h.Handle(context.Background(), Call{CPID: "CP1", Version: ocppj.V16, Action: action, Payload: json.RawMessage(payload)})
		if err != nil {
			t.Fatal(err)
		}
		return string(resp)
	}
	if got := call("StartTransaction", `{"connectorId":1,"idTag":"A","meterStart":100,"timestamp":"2026-01-01T00:00:00Z"}`); got != `{"idTagInfo":{"status":"Accepted"},"transactionId":1}` {
		t.Fatalf("first start: %s", got)
	}
	if got := call("StartTransaction", `{"connectorId":2,"idTag":"B","meterStart":0,"timestamp":"2026-01-01T00:00:00Z"}`); got != `{"idTagInfo":{"status":"Accepted"},"transactionId":2}` {
		t.Fatalf("second start: %s", got)
	}
	if got := call("StopTransaction", `{"transactionId":1,"meterStop":600,"timestamp":"2026-01-01T00:10:00Z"}`); got != `{}` {
		t.Fatalf("stop without idTag: %s", got)
	}
	if got := call("StopTransaction", `{"transactionId":2,"idTag":"B","meterStop":5,"timestamp":"2026-01-01T00:10:00Z"}`); got != `{"idTagInfo":{"status":"Accepted"}}` {
		t.Fatalf("stop with idTag: %s", got)
	}
	tx, ok := store.Get("CP1", "1")
	if !ok || tx.Active || *tx.MeterStart != 100 || *tx.MeterStop != 600 || tx.ConnectorID != 1 || tx.IDTag != "A" {
		t.Fatalf("transaction 1 = %+v", tx)
	}
	if active := store.List(txn.Filter{ActiveOnly: true}); len(active) != 0 {
		t.Fatalf("active = %+v", active)
	}
}

func TestTransactionSemantics2x(t *testing.T) {
	store := txn.New()
	h := New(Options{Txns: store})
	call := func(payload string) string {
		t.Helper()
		resp, err := h.Handle(context.Background(), Call{CPID: "CP1", Version: ocppj.V201, Action: "TransactionEvent", Payload: json.RawMessage(payload)})
		if err != nil {
			t.Fatal(err)
		}
		return string(resp)
	}
	if got := call(`{"eventType":"Started","timestamp":"2026-01-01T00:00:00Z","triggerReason":"Authorized","seqNo":0,"transactionInfo":{"transactionId":"tx-9","chargingState":"EVConnected"},"idToken":{"idToken":"A","type":"ISO14443"},"evse":{"id":1,"connectorId":1},"meterValue":[{"timestamp":"2026-01-01T00:00:00Z","sampledValue":[{"value":1.5,"unitOfMeasure":{"unit":"kWh"}}]}]}`); got != `{"idTokenInfo":{"status":"Accepted"}}` {
		t.Fatalf("started: %s", got)
	}
	if got := call(`{"eventType":"Updated","timestamp":"2026-01-01T00:01:00Z","triggerReason":"ChargingStateChanged","seqNo":1,"transactionInfo":{"transactionId":"tx-9","chargingState":"Charging"}}`); got != `{}` {
		t.Fatalf("updated: %s", got)
	}
	tx, _ := store.Get("CP1", "tx-9")
	if !tx.Active || tx.ChargingState != "Charging" || tx.EVSEID != 1 || *tx.MeterStart != 1500 || *tx.LastSeqNo != 1 {
		t.Fatalf("after update: %+v", tx)
	}
	call(`{"eventType":"Ended","timestamp":"2026-01-01T00:02:00Z","triggerReason":"StopAuthorized","seqNo":2,"transactionInfo":{"transactionId":"tx-9","stoppedReason":"Local"},"meterValue":[{"timestamp":"2026-01-01T00:02:00Z","sampledValue":[{"value":2500,"measurand":"Energy.Active.Import.Register"}]}]}`)
	tx, _ = store.Get("CP1", "tx-9")
	if tx.Active || tx.StoppedReason != "Local" || *tx.MeterStop != 2500 || tx.Ended == nil || !tx.Ended.Equal(time.Date(2026, 1, 1, 0, 2, 0, 0, time.UTC)) {
		t.Fatalf("after end: %+v", tx)
	}
}

func TestOverrideAndObserve(t *testing.T) {
	h := New(Options{Txns: txn.New()})
	h.Override(ocppj.V16, "BootNotification", func(ctx context.Context, call Call) (json.RawMessage, error) {
		return json.RawMessage(`{"currentTime":"2026-01-01T00:00:00Z","interval":60,"status":"Pending"}`), nil
	})
	var seen []string
	h.Observe(func(_ context.Context, call Call, resp json.RawMessage, err error) {
		seen = append(seen, string(call.Version)+" "+call.Action+" "+string(resp))
	})
	_, _ = h.Handle(context.Background(), Call{CPID: "CP1", Version: ocppj.V16, Action: "BootNotification", Payload: json.RawMessage(`{}`)})
	_, _ = h.Handle(context.Background(), Call{CPID: "CP1", Version: ocppj.V201, Action: "Heartbeat", Payload: json.RawMessage(`{}`)})
	if len(seen) != 2 || seen[0] != `1.6 BootNotification {"currentTime":"2026-01-01T00:00:00Z","interval":60,"status":"Pending"}` {
		t.Fatalf("observed %q", seen)
	}
}

func TestIDTokenGroups(t *testing.T) {
	reg, err := actions.Schemas()
	if err != nil {
		t.Fatal(err)
	}
	long := "GROUP-LONGER-THAN-TWENTY"
	h := New(Options{
		Txns:            txn.New(),
		IDTokenStatuses: map[string]string{"tag-b": "Blocked"},
		IDTokenGroups:   map[string]string{"tag-a": "FAMILY", "tag-b": "FAMILY", "tag-long": long},
	})
	answer := func(v ocppj.Version, action, payload string) string {
		t.Helper()
		resp, err := h.Handle(context.Background(), Call{CPID: "CP1", Version: v, Action: action, Payload: json.RawMessage(payload)})
		if err != nil {
			t.Fatal(err)
		}
		val, _ := reg.Lookup(string(v), action, "response")
		if err := val.Validate(resp); err != nil {
			t.Errorf("%s %s: %s is not schema-valid: %v", v, action, resp, err)
		}
		return string(resp)
	}
	// 1.6: parentIdTag in Authorize and StartTransaction, with the status of the token.
	for _, c := range []struct{ tag, want string }{
		{"Tag-A", `{"idTagInfo":{"parentIdTag":"FAMILY","status":"Accepted"}}`},
		{"TAG-B", `{"idTagInfo":{"parentIdTag":"FAMILY","status":"Blocked"}}`},
		{"TAG-LONG", `{"idTagInfo":{"status":"Accepted"}}`},
		{"OTHER", `{"idTagInfo":{"status":"Accepted"}}`},
	} {
		if got := answer(ocppj.V16, "Authorize", `{"idTag":"`+c.tag+`"}`); got != c.want {
			t.Errorf("1.6 Authorize %s: %s", c.tag, got)
		}
	}
	if got := answer(ocppj.V16, "StartTransaction", `{"connectorId":1,"idTag":"tag-a","meterStart":0,"timestamp":"2026-01-01T00:00:00Z"}`); got != `{"idTagInfo":{"parentIdTag":"FAMILY","status":"Accepted"},"transactionId":1}` {
		t.Errorf("1.6 StartTransaction: %s", got)
	}
	// 2.x: groupIdToken of type Central in Authorize and TransactionEvent.
	for _, v := range []ocppj.Version{ocppj.V201, ocppj.V21} {
		for _, c := range []struct{ tag, want string }{
			{"tag-A", `{"idTokenInfo":{"groupIdToken":{"idToken":"FAMILY","type":"Central"},"status":"Accepted"}}`},
			{"TAG-B", `{"idTokenInfo":{"groupIdToken":{"idToken":"FAMILY","type":"Central"},"status":"Blocked"}}`},
			{"TAG-LONG", `{"idTokenInfo":{"groupIdToken":{"idToken":"` + long + `","type":"Central"},"status":"Accepted"}}`},
			{"OTHER", `{"idTokenInfo":{"status":"Accepted"}}`},
		} {
			if got := answer(v, "Authorize", `{"idToken":{"idToken":"`+c.tag+`","type":"ISO14443"}}`); got != c.want {
				t.Errorf("%s Authorize %s: %s", v, c.tag, got)
			}
			ev := `{"eventType":"Started","timestamp":"2026-01-01T00:00:00Z","triggerReason":"Authorized","seqNo":0,"transactionInfo":{"transactionId":"t-` + c.tag + `"},"idToken":{"idToken":"` + c.tag + `","type":"ISO14443"}}`
			if got := answer(v, "TransactionEvent", ev); got != c.want {
				t.Errorf("%s TransactionEvent %s: %s", v, c.tag, got)
			}
		}
	}
}

func TestIDTokenEVSEs(t *testing.T) {
	reg, err := actions.Schemas()
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{
		Txns:            txn.New(),
		IDTokenStatuses: map[string]string{"tag-blk": "Blocked", "tag-none-exp": "Expired"},
		IDTokenEVSEs:    map[string][]int{"tag-e1": {1}, "tag-e12": {1, 2}, "tag-none": {}, "tag-none-exp": {}, "tag-blk": {2}},
	})
	answer := func(v ocppj.Version, action, payload string) string {
		t.Helper()
		resp, err := h.Handle(context.Background(), Call{CPID: "CP1", Version: v, Action: action, Payload: json.RawMessage(payload)})
		if err != nil {
			t.Fatal(err)
		}
		val, _ := reg.Lookup(string(v), action, "response")
		if err := val.Validate(resp); err != nil {
			t.Errorf("%s %s: %s is not schema-valid: %v", v, action, resp, err)
		}
		return string(resp)
	}
	for _, v := range []ocppj.Version{ocppj.V201, ocppj.V21} {
		for _, c := range []struct{ tag, want string }{
			{"OTHER", `{"idTokenInfo":{"status":"Accepted"}}`},
			{"Tag-E1", `{"idTokenInfo":{"evseId":[1],"status":"Accepted"}}`},
			{"TAG-E12", `{"idTokenInfo":{"evseId":[1,2],"status":"Accepted"}}`},
			{"tag-none", `{"idTokenInfo":{"status":"NotAtThisLocation"}}`},
			{"TAG-NONE-EXP", `{"idTokenInfo":{"status":"Expired"}}`},
			{"TAG-BLK", `{"idTokenInfo":{"evseId":[2],"status":"Blocked"}}`},
		} {
			if got := answer(v, "Authorize", `{"idToken":{"idToken":"`+c.tag+`","type":"ISO14443"}}`); got != c.want {
				t.Errorf("%s Authorize %s: %s", v, c.tag, got)
			}
			ev := `{"eventType":"Started","timestamp":"2026-01-01T00:00:00Z","triggerReason":"Authorized","seqNo":0,"transactionInfo":{"transactionId":"t-` + c.tag + `"},"idToken":{"idToken":"` + c.tag + `","type":"ISO14443"}}`
			if got := answer(v, "TransactionEvent", ev); got != c.want {
				t.Errorf("%s TransactionEvent %s: %s", v, c.tag, got)
			}
		}
	}
	// 1.6 has no EVSE restriction: the list is ignored.
	for _, c := range []struct{ tag, want string }{{"TAG-E1", "Accepted"}, {"TAG-NONE", "Accepted"}, {"TAG-BLK", "Blocked"}} {
		if got := answer(ocppj.V16, "Authorize", `{"idTag":"`+c.tag+`"}`); got != `{"idTagInfo":{"status":"`+c.want+`"}}` {
			t.Errorf("1.6 Authorize %s: %s", c.tag, got)
		}
	}
}

func TestDataTransferVendors(t *testing.T) {
	reg, err := actions.Schemas()
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{Txns: txn.New(), DataTransferVendors: map[string][]string{"com.example": {}, "org.Acme": {"Ping", "Status"}}})
	for _, v := range actions.Versions {
		for _, c := range []struct{ payload, want string }{
			{`{"vendorId":"other"}`, "UnknownVendorId"},
			{`{"vendorId":"com.example"}`, "Accepted"},
			{`{"vendorId":"com.example","messageId":"anything","data":"x"}`, "Accepted"},
			{`{"vendorId":"org.Acme","messageId":"Ping"}`, "Accepted"},
			{`{"vendorId":"org.Acme","messageId":"Status"}`, "Accepted"},
			{`{"vendorId":"org.Acme","messageId":"Other"}`, "UnknownMessageId"},
			{`{"vendorId":"org.Acme"}`, "UnknownMessageId"},
			// Case: 1.6 ids are CiStrings, 2.x ids are compared exactly.
			{`{"vendorId":"ORG.ACME","messageId":"ping"}`, map[bool]string{true: "Accepted", false: "UnknownVendorId"}[v == ocppj.V16]},
			{`{"vendorId":"org.Acme","messageId":"ping"}`, map[bool]string{true: "Accepted", false: "UnknownMessageId"}[v == ocppj.V16]},
		} {
			resp, err := h.Handle(context.Background(), Call{Version: v, Action: "DataTransfer", Payload: json.RawMessage(c.payload)})
			if err != nil || string(resp) != `{"status":"`+c.want+`"}` {
				t.Errorf("%s %s: %s, %v; want %s", v, c.payload, resp, err, c.want)
			}
			val, _ := reg.Lookup(string(v), "DataTransfer", "response")
			if err := val.Validate(resp); err != nil {
				t.Errorf("%s: %v", v, err)
			}
		}
	}
}

func TestTariffTotalCost(t *testing.T) {
	reg, err := actions.Schemas()
	if err != nil {
		t.Fatal(err)
	}
	event := func(typ, id, meter string, token bool) string {
		s := `{"eventType":"` + typ + `","timestamp":"2026-01-01T00:00:00Z","triggerReason":"Authorized","seqNo":0,"transactionInfo":{"transactionId":"` + id + `"}`
		if meter != "" {
			s += `,"meterValue":[{"timestamp":"2026-01-01T00:00:00Z","sampledValue":[{"value":` + meter + `}]}]`
		}
		if token {
			s += `,"idToken":{"idToken":"T","type":"ISO14443"}`
		}
		return s + `}`
	}
	run := func(price *float64, steps [][2]string) []string {
		t.Helper()
		h := New(Options{Txns: txn.New(), TariffPerKWh: price})
		var out []string
		for _, st := range steps {
			resp, err := h.Handle(context.Background(), Call{CPID: "CP1", Version: ocppj.V201, Action: "TransactionEvent", Payload: json.RawMessage(st[0])})
			if err != nil {
				t.Fatal(err)
			}
			val, _ := reg.Lookup("2.0.1", "TransactionEvent", "response")
			if err := val.Validate(resp); err != nil {
				t.Errorf("%s is not schema-valid: %v", resp, err)
			}
			if string(resp) != st[1] {
				t.Errorf("price %v, %s: %s, want %s", price, st[0], resp, st[1])
			}
			out = append(out, string(resp))
		}
		return out
	}
	free, priced := 0.0, 0.3
	// Free: 0.00 on Ended, even without meter values; nothing on Started/Updated.
	run(&free, [][2]string{
		{event("Started", "a", "", true), `{"idTokenInfo":{"status":"Accepted"}}`},
		{event("Updated", "a", "", false), `{}`},
		{event("Ended", "a", "", false), `{"totalCost":0.00}`},
	})
	// Priced: 12.345 kWh x 0.3 = 3.7035 -> 3.70.
	run(&priced, [][2]string{
		{event("Started", "b", "1000", false), `{}`},
		{event("Ended", "b", "13345", true), `{"idTokenInfo":{"status":"Accepted"},"totalCost":3.70}`},
	})
	// Priced without both readings: the cost is not known, nothing is answered.
	run(&priced, [][2]string{
		{event("Started", "c", "", false), `{}`},
		{event("Ended", "c", "5000", false), `{}`},
	})
	// No flag: unchanged answers.
	run(nil, [][2]string{
		{event("Started", "d", "0", false), `{}`},
		{event("Ended", "d", "5000", true), `{"idTokenInfo":{"status":"Accepted"}}`},
	})
}

// --id-token-groups and --id-token-evses combine in one 2.x idTokenInfo.
func TestIDTokenGroupsWithEVSEs(t *testing.T) {
	h := New(Options{
		Txns:          txn.New(),
		IDTokenGroups: map[string]string{"tag-a": "FAMILY"},
		IDTokenEVSEs:  map[string][]int{"tag-a": {2}},
	})
	resp, err := h.Handle(context.Background(), Call{CPID: "CP1", Version: ocppj.V201, Action: "Authorize", Payload: json.RawMessage(`{"idToken":{"idToken":"TAG-A","type":"ISO14443"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"idTokenInfo":{"evseId":[2],"groupIdToken":{"idToken":"FAMILY","type":"Central"},"status":"Accepted"}}`; string(resp) != want {
		t.Fatalf("got %s, want %s", resp, want)
	}
}
