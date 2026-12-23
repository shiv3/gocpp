package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/config"
	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/cp"
)

// TestBootStatusesOverTheWire drives --boot-statuses on 2.0.1 connections:
// Pending, SecurityError, a CALL triggered through the control API, then
// Accepted; and a Rejected charge point.
func TestBootStatusesOverTheWire(t *testing.T) {
	s := start(t, func(c *config.Config) {
		c.BootStatuses = map[string]config.BootStatus{"CP-P": {Status: "Pending", Boots: 1}, "CP-R": {Status: "Rejected"}}
	})
	pend := s.mustDial("CP-P", "ocpp2.0.1", nil)
	rej := s.mustDial("CP-R", "ocpp2.0.1", nil)
	boot := `{"reason":"PowerUp","chargingStation":{"model":"M","vendorName":"V"}}`
	status := `{"timestamp":"2026-01-01T00:00:00Z","connectorStatus":"Available","evseId":1,"connectorId":1}`
	code := func(c *cp.Client, action, payload string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := cp.CallRaw(ctx, c, action, []byte(payload))
		var ce *ocppj.CallError
		if errors.As(err, &ce) {
			return string(ce.Code)
		}
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		return ""
	}
	if got := callRaw(t, pend, "BootNotification", boot); !strings.Contains(got, `"status":"Pending"`) {
		t.Fatalf("pending boot: %s", got)
	}
	if got := code(pend, "StatusNotification", status); got != "SecurityError" {
		t.Errorf("pending StatusNotification: %q", got)
	}
	// TriggerMessage from the control API: the station's answer does not
	// matter (this test station implements none), the trigger is noted.
	s.control(http.MethodPost, "/command", `{"cpId":"CP-P","action":"TriggerMessage","payload":{"requestedMessage":"StatusNotification"}}`)
	if got := code(pend, "StatusNotification", status); got != "" {
		t.Errorf("triggered StatusNotification: %q", got)
	}
	if got := code(pend, "Heartbeat", `{}`); got != "SecurityError" {
		t.Errorf("pending Heartbeat: %q", got)
	}
	if got := callRaw(t, pend, "BootNotification", boot); !strings.Contains(got, `"status":"Accepted"`) {
		t.Fatalf("second boot: %s", got)
	}
	if got := code(pend, "Heartbeat", `{}`); got != "" {
		t.Errorf("accepted Heartbeat: %q", got)
	}
	if got := callRaw(t, rej, "BootNotification", boot); !strings.Contains(got, `"status":"Rejected"`) || !strings.Contains(got, `"interval":300`) {
		t.Fatalf("rejected boot: %s", got)
	}
	if got := code(rej, "Heartbeat", `{}`); got != "SecurityError" {
		t.Errorf("rejected Heartbeat: %q", got)
	}
}
