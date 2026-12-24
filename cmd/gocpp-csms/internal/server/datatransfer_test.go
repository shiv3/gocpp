package server

import (
	"testing"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/config"
)

// TestDataTransferVendorsOverTheWire checks --data-transfer-vendors answers on
// 1.6 and 2.0.1 connections.
func TestDataTransferVendorsOverTheWire(t *testing.T) {
	s := start(t, func(c *config.Config) {
		c.DataTransferVendors = map[string][]string{"org.acme": {"Ping"}}
	})
	c16 := s.mustDial("CP16", "ocpp1.6", nil)
	c201 := s.mustDial("CP201", "ocpp2.0.1", nil)
	for _, c := range []struct{ payload, want string }{
		{`{"vendorId":"org.acme","messageId":"Ping"}`, `{"status":"Accepted"}`},
		{`{"vendorId":"org.acme","messageId":"Pong"}`, `{"status":"UnknownMessageId"}`},
		{`{"vendorId":"com.other","messageId":"Ping"}`, `{"status":"UnknownVendorId"}`},
	} {
		if got := callRaw(t, c16, "DataTransfer", c.payload); got != c.want {
			t.Errorf("1.6 %s: %s", c.payload, got)
		}
		if got := callRaw(t, c201, "DataTransfer", c.payload); got != c.want {
			t.Errorf("2.0.1 %s: %s", c.payload, got)
		}
	}
}
