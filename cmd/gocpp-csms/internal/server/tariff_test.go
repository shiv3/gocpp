package server

import (
	"testing"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/config"
)

// TestTariffTotalCostOverTheWire checks --tariff-per-kwh on a 2.0.1 connection.
func TestTariffTotalCostOverTheWire(t *testing.T) {
	price := 0.5
	s := start(t, func(c *config.Config) { c.TariffPerKWh = &price })
	c201 := s.mustDial("CP201", "ocpp2.0.1", nil)
	ev := func(typ, kwh string) string {
		return `{"eventType":"` + typ + `","timestamp":"2026-01-01T00:00:00Z","triggerReason":"Authorized","seqNo":0,"transactionInfo":{"transactionId":"t1"},"meterValue":[{"timestamp":"2026-01-01T00:00:00Z","sampledValue":[{"value":` + kwh + `,"unitOfMeasure":{"unit":"kWh"}}]}]}`
	}
	if got := callRaw(t, c201, "TransactionEvent", ev("Started", "1")); got != `{}` {
		t.Errorf("Started: %s", got)
	}
	if got := callRaw(t, c201, "TransactionEvent", ev("Ended", "11")); got != `{"totalCost":5.00}` {
		t.Errorf("Ended: %s", got)
	}
}
