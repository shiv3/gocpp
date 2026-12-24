package station_test

import (
	"testing"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/station"
	"github.com/shiv3/gocpp/core/ocppj"
)

// OCPP 2.x StatusNotification carries evseId + connectorStatus; the registry
// keys connectors by evse id and applies the same ordering rule as 1.6.
func TestStatusNotification2x(t *testing.T) {
	r := station.NewRegistry(nil)
	ch := observe(r, ocppj.V201, "StatusNotification", `{"timestamp":"2026-01-01T10:00:10Z","connectorStatus":"Occupied","evseId":1,"connectorId":1}`, `{}`)
	if !ch.StatusChanged || ch.ConnectorID != 1 || ch.Status != "Occupied" {
		t.Fatalf("change = %+v", ch)
	}
	// Same status again is not a change.
	ch = observe(r, ocppj.V201, "StatusNotification", `{"timestamp":"2026-01-01T10:00:11Z","connectorStatus":"Occupied","evseId":1,"connectorId":1}`, `{}`)
	if ch.StatusChanged {
		t.Error("repeat status reported as change")
	}
	// An older report is ignored.
	ch = observe(r, ocppj.V201, "StatusNotification", `{"timestamp":"2026-01-01T10:00:01Z","connectorStatus":"Available","evseId":1,"connectorId":1}`, `{}`)
	if ch.StatusChanged || connector(t, r).Status != "Occupied" {
		t.Errorf("stale status applied: %+v", connector(t, r))
	}
	// Malformed payload changes nothing.
	ch = observe(r, ocppj.V201, "StatusNotification", `{"evseId":"x"}`, `{}`)
	if ch.StatusChanged {
		t.Error("malformed payload changed status")
	}
}

func TestMeterValues2xStored(t *testing.T) {
	r := station.NewRegistry(nil)
	observe(r, ocppj.V201, "MeterValues", `{"evseId":1,"meterValue":[{"timestamp":"2026-01-01T10:00:00Z","sampledValue":[{"value":42,"measurand":"Energy.Active.Import.Register","unitOfMeasure":{"unit":"Wh"}}]}]}`, `{}`)
	c := connector(t, r)
	if len(c.Measurements) == 0 {
		t.Fatalf("no measurements stored: %+v", c)
	}
	observe(r, ocppj.V201, "MeterValues", `not json`, `{}`)
}

// A NotifyEvent for Connector.AvailabilityState updates the connector status;
// other components and variables are ignored.
func TestNotifyEventAvailability(t *testing.T) {
	r := station.NewRegistry(nil)
	observe(r, ocppj.V201, "NotifyEvent", `{"eventData":[
		{"timestamp":"2026-01-01T10:00:00Z","actualValue":"Unavailable","component":{"name":"Connector","evse":{"id":1}},"variable":{"name":"AvailabilityState"}},
		{"timestamp":"2026-01-01T10:00:00Z","actualValue":"Faulted","component":{"name":"Connector","evse":{"id":2}},"variable":{"name":"Other"}},
		{"timestamp":"2026-01-01T10:00:00Z","actualValue":"Faulted","component":{"name":"Connector"},"variable":{"name":"AvailabilityState"}}]}`, `{}`)
	s, _ := r.Snapshot("CP")
	if len(s.Connectors) != 1 || s.Connectors[0].Status != "Unavailable" {
		t.Errorf("connectors = %+v", s.Connectors)
	}
	observe(r, ocppj.V201, "NotifyEvent", `oops`, `{}`)
}

func TestLimitsSetReplaceClear(t *testing.T) {
	r := station.NewRegistry(nil)
	r.SetLimit("CP", station.Limit{ConnectorID: 1, Purpose: "TxProfile", Value: 10})
	r.SetLimit("CP", station.Limit{ConnectorID: 1, Purpose: "TxDefaultProfile", Value: 20})
	r.SetLimit("CP", station.Limit{ConnectorID: 2, Purpose: "TxProfile", Value: 30})
	r.SetLimit("CP", station.Limit{ConnectorID: 1, Purpose: "TxProfile", Value: 11}) // replaces
	s, _ := r.Snapshot("CP")
	if len(s.Limits) != 3 || s.Limits[0].Value != 11 || s.Limits[0].At.IsZero() {
		t.Fatalf("limits = %+v", s.Limits)
	}

	tests := []struct {
		name      string
		connector int
		purpose   string
		want      int
	}{
		{"connector and purpose", 1, "TxProfile", 2},
		{"connector, any purpose", 1, "", 1},
		{"any connector, one purpose", -1, "TxProfile", 1},
		{"everything", -1, "", 0},
		{"no match", 9, "", 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := station.NewRegistry(nil)
			r.SetLimit("CP", station.Limit{ConnectorID: 1, Purpose: "TxProfile"})
			r.SetLimit("CP", station.Limit{ConnectorID: 1, Purpose: "TxDefaultProfile"})
			r.SetLimit("CP", station.Limit{ConnectorID: 2, Purpose: "TxProfile"})
			r.ClearLimits("CP", tc.connector, tc.purpose)
			s, _ := r.Snapshot("CP")
			if len(s.Limits) != tc.want {
				t.Errorf("limits = %+v, want %d", s.Limits, tc.want)
			}
		})
	}
}

func TestSetupStepsAndSnapshotIsolation(t *testing.T) {
	r := station.NewRegistry(nil)
	r.AddStep("CP", "GetConfiguration", "d", "ok")
	r.AddStep("CP", "Reset", "", "failed")
	s, _ := r.Snapshot("CP")
	if len(s.Setup) != 2 || s.Setup[1].Result != "failed" || s.Setup[0].At.IsZero() {
		t.Fatalf("setup = %+v", s.Setup)
	}
	// Mutating a snapshot does not reach the registry.
	s.Setup[0].Result = "changed"
	s.Config["k"] = "v"
	s2, _ := r.Snapshot("CP")
	if s2.Setup[0].Result != "ok" || len(s2.Config) != 0 {
		t.Errorf("snapshot aliases registry state: %+v", s2)
	}
	r.ResetSetup("CP")
	s3, _ := r.Snapshot("CP")
	if len(s3.Setup) != 0 {
		t.Errorf("setup not cleared: %+v", s3.Setup)
	}
}

func TestListOrderedAndUnknownSnapshot(t *testing.T) {
	r := station.NewRegistry(nil)
	if _, ok := r.Snapshot("nope"); ok {
		t.Error("unknown station found")
	}
	for _, id := range []string{"b", "c", "a"} {
		r.Mutate(id, func(s *station.Station) {})
	}
	l := r.List()
	if len(l) != 3 || l[0].ID != "a" || l[1].ID != "b" || l[2].ID != "c" {
		t.Errorf("list order = %+v", l)
	}
}
