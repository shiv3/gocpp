package inbound

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/actions"
	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/config"
	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/txn"
	"github.com/shiv3/gocpp/core/observability"
	"github.com/shiv3/gocpp/core/ocppj"
)

func TestBootStatuses(t *testing.T) {
	reg, err := actions.Schemas()
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{Txns: txn.New(), BootStatuses: map[string]config.BootStatus{
		"PEND1": {Status: "Pending", Boots: 1},
		"REJ":   {Status: "Rejected"},
		"P16":   {Status: "Pending"},
	}})
	call := func(cp string, v ocppj.Version, action, payload string) (string, string) {
		t.Helper()
		resp, err := h.Handle(context.Background(), Call{CPID: cp, Version: v, Action: action, Payload: json.RawMessage(payload)})
		var ce *ocppj.CallError
		if errors.As(err, &ce) {
			return "", string(ce.Code)
		}
		if err != nil {
			t.Fatal(err)
		}
		val, _ := reg.Lookup(string(v), action, "response")
		if err := val.Validate(resp); err != nil {
			t.Errorf("%s %s: %s is not schema-valid: %v", v, action, resp, err)
		}
		return string(resp), ""
	}
	bootStatus := func(cp string, v ocppj.Version) string {
		t.Helper()
		payload := `{"reason":"PowerUp","chargingStation":{"model":"M","vendorName":"V"}}`
		if v == ocppj.V16 {
			payload = `{"chargePointVendor":"V","chargePointModel":"M"}`
		}
		resp, code := call(cp, v, "BootNotification", payload)
		var r struct{ Status string }
		if code != "" || json.Unmarshal([]byte(resp), &r) != nil {
			t.Fatalf("%s boot: %s %s", cp, resp, code)
		}
		return r.Status
	}
	trigger := func(cp, action, payload string) {
		h.ObserveBootFrames(context.Background(), observability.FrameEvent{
			CPID: cp, Version: ocppj.V201, Direction: observability.FrameOut, Type: ocppj.Call, Action: action,
			Raw: []byte(`[2,"m1","` + action + `",` + payload + `]`),
		})
	}
	status := `{"timestamp":"2026-01-01T00:00:00Z","connectorStatus":"Available","evseId":1,"connectorId":1}`

	// Before any boot answer nothing is gated.
	if _, code := call("PEND1", ocppj.V201, "Heartbeat", `{}`); code != "" {
		t.Errorf("before boot: %s", code)
	}
	// Pending: other CALLs get SecurityError (B02.FR.09) ...
	if got := bootStatus("PEND1", ocppj.V201); got != "Pending" {
		t.Fatalf("first boot: %s", got)
	}
	for _, a := range [][2]string{{"Heartbeat", `{}`}, {"StatusNotification", status}, {"NotifyReport", `{}`}} {
		if _, code := call("PEND1", ocppj.V201, a[0], a[1]); code != "SecurityError" {
			t.Errorf("pending %s: %q", a[0], code)
		}
	}
	// ... except what the CSMS triggered.
	trigger("PEND1", "TriggerMessage", `{"requestedMessage":"StatusNotification","evse":{"id":1,"connectorId":1}}`)
	trigger("PEND1", "GetBaseReport", `{"requestId":1,"reportBase":"FullInventory"}`)
	trigger("PEND1", "TriggerMessage", `{"requestedMessage":"SignChargingStationCertificate"}`)
	for _, a := range [][2]string{{"StatusNotification", status}, {"NotifyReport", `{}`}, {"SignCertificate", `{"csr":"x"}`}} {
		if _, code := call("PEND1", ocppj.V201, a[0], a[1]); code != "" {
			t.Errorf("triggered %s: %q", a[0], code)
		}
	}
	if _, code := call("PEND1", ocppj.V201, "Heartbeat", `{}`); code != "SecurityError" {
		t.Errorf("untriggered Heartbeat: %q", code)
	}
	// Second boot: Pending:1 is used up, Accepted, nothing gated any more.
	if got := bootStatus("PEND1", ocppj.V201); got != "Accepted" {
		t.Fatalf("second boot: %s", got)
	}
	if _, code := call("PEND1", ocppj.V201, "Heartbeat", `{}`); code != "" {
		t.Errorf("accepted: %s", code)
	}
	// Rejected stays Rejected; triggers do not open it (B03.FR.07).
	for i := 0; i < 2; i++ {
		if got := bootStatus("REJ", ocppj.V21); got != "Rejected" {
			t.Fatalf("rejected boot %d: %s", i, got)
		}
	}
	trigger("REJ", "TriggerMessage", `{"requestedMessage":"Heartbeat"}`)
	if _, code := call("REJ", ocppj.V21, "Heartbeat", `{}`); code != "SecurityError" {
		t.Errorf("rejected Heartbeat: %q", code)
	}
	// 1.6: the boot answer is Pending, other CALLs are answered as usual.
	if got := bootStatus("P16", ocppj.V16); got != "Pending" {
		t.Fatalf("1.6 boot: %s", got)
	}
	if resp, code := call("P16", ocppj.V16, "Heartbeat", `{}`); code != "" || !strings.Contains(resp, "currentTime") {
		t.Errorf("1.6 heartbeat: %s %s", resp, code)
	}
	// Unlisted charge points: Accepted and ungated.
	if got := bootStatus("OTHER", ocppj.V201); got != "Accepted" {
		t.Errorf("unlisted: %s", got)
	}
}
