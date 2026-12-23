package station_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/inbound"
	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/station"
	"github.com/shiv3/gocpp/core/ocppj"
)

// The OCPP 2.x side of the station model: connectors are keyed by EVSE id
// (package doc), and the model is built from StatusNotification, NotifyEvent,
// MeterValues and TransactionEvent.

func measurements(t *testing.T, r *station.Registry) map[string]station.Measurement {
	t.Helper()
	got := map[string]station.Measurement{}
	for _, m := range connector(t, r).Measurements {
		got[m.Measurand+"/"+m.Phase] = m
	}
	return got
}

// OCPP 2.0.1 Part 2 UnitOfMeasureType: "multiplier ... represents the exponent
// to base 10"; unit "Default = Wh if the (default) measurand is an Energy
// type". Values are stored in the base unit (Measurement doc).
func TestMeterValues2xUnitOfMeasure(t *testing.T) {
	r := station.NewRegistry(nil)
	observe(r, ocppj.V201, "MeterValues", `{"evseId":1,"meterValue":[{"timestamp":"2026-01-01T10:00:00Z","sampledValue":[
		{"value":2.5,"measurand":"Energy.Active.Import.Register","unitOfMeasure":{"unit":"kWh"}},
		{"value":72,"measurand":"Power.Active.Import","unitOfMeasure":{"unit":"W","multiplier":2}},
		{"value":16,"measurand":"Current.Import","phase":"L1"},
		{"value":11,"measurand":"Energy.Active.Export.Register"}]}]}`, `{}`)
	got := measurements(t, r)
	for key, want := range map[string]struct {
		v    float64
		unit string
	}{
		"Energy.Active.Import.Register/": {2500, "Wh"},
		"Power.Active.Import/":           {7200, "W"},
		"Current.Import/L1":              {16, "A"},
		"Energy.Active.Export.Register/": {11, "Wh"},
	} {
		if m, ok := got[key]; !ok || m.Value != want.v || m.Unit != want.unit {
			t.Errorf("%s = %+v, want %v %s", key, m, want.v, want.unit)
		}
	}
}

// OCPP 2.0.1 Part 2 G01, alternative scenario: instead of a
// StatusNotificationRequest a station can send NotifyEvent with component
// "Connector", the EVSE in evse.id and variable "AvailabilityState".
func TestNotifyEventAvailabilityStateSetsTheStatus(t *testing.T) {
	r := station.NewRegistry(nil)
	observe(r, ocppj.V201, "NotifyEvent", `{"generatedAt":"2026-01-01T10:00:00Z","seqNo":0,"eventData":[
		{"eventId":1,"timestamp":"2026-01-01T10:00:00Z","trigger":"Delta","actualValue":"Occupied","eventNotificationType":"HardWiredNotification",
		 "component":{"name":"Connector","evse":{"id":1,"connectorId":1}},"variable":{"name":"AvailabilityState"}}]}`, `{}`)
	if got := connector(t, r).Status; got != "Occupied" {
		t.Fatalf("status = %q, want Occupied", got)
	}
	// Another component's AvailabilityState, or another variable, is not
	// the connector status.
	observe(r, ocppj.V201, "NotifyEvent", `{"generatedAt":"2026-01-01T10:00:05Z","seqNo":1,"eventData":[
		{"eventId":2,"timestamp":"2026-01-01T10:00:05Z","trigger":"Delta","actualValue":"Unavailable","eventNotificationType":"HardWiredNotification",
		 "component":{"name":"EVSE","evse":{"id":1}},"variable":{"name":"AvailabilityState"}},
		{"eventId":3,"timestamp":"2026-01-01T10:00:05Z","trigger":"Delta","actualValue":"Faulted","eventNotificationType":"HardWiredNotification",
		 "component":{"name":"Connector","evse":{"id":1,"connectorId":1}},"variable":{"name":"Problem"}}]}`, `{}`)
	if got := connector(t, r).Status; got != "Occupied" {
		t.Errorf("status = %q after unrelated events, want Occupied", got)
	}
	// An older report arriving late is ignored, as for StatusNotification.
	observe(r, ocppj.V201, "NotifyEvent", `{"generatedAt":"2026-01-01T09:59:00Z","seqNo":2,"eventData":[
		{"eventId":4,"timestamp":"2026-01-01T09:59:00Z","trigger":"Delta","actualValue":"Available","eventNotificationType":"HardWiredNotification",
		 "component":{"name":"Connector","evse":{"id":1,"connectorId":1}},"variable":{"name":"AvailabilityState"}}]}`, `{}`)
	if got := connector(t, r).Status; got != "Occupied" {
		t.Errorf("stale event applied: status = %q", got)
	}
}

// 2.x StatusNotification names the EVSE in evseId; the model keys the
// connector by it (package doc).
func TestStatusNotification2xKeysByEVSE(t *testing.T) {
	r := station.NewRegistry(nil)
	ch := observe(r, ocppj.V201, "StatusNotification", `{"timestamp":"2026-01-01T10:00:00Z","connectorStatus":"Unavailable","evseId":1,"connectorId":1}`, `{}`)
	if !ch.StatusChanged || ch.ConnectorID != 1 || ch.Status != "Unavailable" {
		t.Errorf("change = %+v", ch)
	}
	if got := connector(t, r).Status; got != "Unavailable" {
		t.Errorf("status = %q", got)
	}
}

// OCPP 2.0.1 Part 2 E01.FR.16: "The field evse is only provided in the first
// TransactionEventRequest that occurs after the EV has connected." Later
// events are matched to the EVSE by transaction id.
func TestTransactionEventWithoutEVSEFindsTheConnectorByTransaction(t *testing.T) {
	r := station.NewRegistry(nil)
	observe(r, ocppj.V201, "TransactionEvent", `{"eventType":"Started","timestamp":"2026-01-01T10:00:00Z","triggerReason":"Authorized","seqNo":0,
		"transactionInfo":{"transactionId":"tx-1"},"evse":{"id":1,"connectorId":1}}`, `{}`)
	observe(r, ocppj.V201, "TransactionEvent", `{"eventType":"Updated","timestamp":"2026-01-01T10:01:00Z","triggerReason":"MeterValuePeriodic","seqNo":1,
		"transactionInfo":{"transactionId":"tx-1"},
		"meterValue":[{"timestamp":"2026-01-01T10:01:00Z","sampledValue":[{"value":1.25,"unitOfMeasure":{"unit":"kWh"}}]}]}`, `{}`)
	if m := measurements(t, r)["Energy.Active.Import.Register/"]; m.Value != 1250 || m.Unit != "Wh" {
		t.Errorf("energy = %+v, want 1250 Wh on EVSE 1", m)
	}
	observe(r, ocppj.V201, "TransactionEvent", `{"eventType":"Ended","timestamp":"2026-01-01T10:02:00Z","triggerReason":"StopAuthorized","seqNo":2,
		"transactionInfo":{"transactionId":"tx-1","stoppedReason":"Local"}}`, `{}`)
	if got := connector(t, r).TransactionID; got != "" {
		t.Errorf("transaction %q survived Ended without evse", got)
	}
}

// A TransactionEvent of a transaction the model does not know, without evse,
// changes no connector.
func TestTransactionEventOfAnUnknownTransactionWithoutEVSEIsIgnored(t *testing.T) {
	r := station.NewRegistry(nil)
	observe(r, ocppj.V201, "TransactionEvent", `{"eventType":"Updated","timestamp":"2026-01-01T10:01:00Z","triggerReason":"MeterValuePeriodic","seqNo":1,
		"transactionInfo":{"transactionId":"ghost"},
		"meterValue":[{"timestamp":"2026-01-01T10:01:00Z","sampledValue":[{"value":5}]}]}`, `{}`)
	s, ok := r.Snapshot("CP")
	if !ok {
		t.Fatal("unknown station")
	}
	for _, c := range s.Connectors {
		if c.TransactionID != "" || len(c.Measurements) != 0 {
			t.Errorf("connector %d changed: %+v", c.ID, c)
		}
	}
}

// Observe "feeds one handled inbound CALL into the model": a CALL whose
// handling failed only counts as a sign of life.
func TestFailedCallOnlyUpdatesLastSeen(t *testing.T) {
	r := station.NewRegistry(nil)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	r.SetClock(func() time.Time { return now })
	ch := r.Observe(inbound.Call{CPID: "CP", Version: ocppj.V201, Action: "StatusNotification",
		Payload: json.RawMessage(`{"timestamp":"2026-01-01T10:00:00Z","connectorStatus":"Faulted","evseId":1,"connectorId":1}`)},
		nil, errors.New("handler failed"))
	if ch.StatusChanged {
		t.Errorf("change = %+v", ch)
	}
	s, ok := r.Snapshot("CP")
	if !ok {
		t.Fatal("unknown station")
	}
	if !s.LastSeen.Equal(now) {
		t.Errorf("lastSeen = %v, want %v", s.LastSeen, now)
	}
	for _, c := range s.Connectors {
		if c.Status != "" {
			t.Errorf("connector %d status %q from a failed call", c.ID, c.Status)
		}
	}
}
