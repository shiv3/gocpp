package server

import (
	"testing"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/config"
)

// TestIDTokenGroupsOverTheWire checks --id-token-groups answers on 1.6 and
// 2.0.1 connections.
func TestIDTokenGroupsOverTheWire(t *testing.T) {
	s := start(t, func(c *config.Config) {
		c.IDTokenGroups = map[string]string{"tag-a": "FAMILY", "tag-b": "FAMILY"}
	})
	c16 := s.mustDial("CP16", "ocpp1.6", nil)
	c201 := s.mustDial("CP201", "ocpp2.0.1", nil)
	if got := callRaw(t, c16, "Authorize", `{"idTag":"TAG-A"}`); got != `{"idTagInfo":{"parentIdTag":"FAMILY","status":"Accepted"}}` {
		t.Errorf("1.6 listed: %s", got)
	}
	if got := callRaw(t, c16, "Authorize", `{"idTag":"OTHER"}`); got != `{"idTagInfo":{"status":"Accepted"}}` {
		t.Errorf("1.6 unlisted: %s", got)
	}
	if got := callRaw(t, c201, "Authorize", `{"idToken":{"idToken":"tag-b","type":"ISO14443"}}`); got != `{"idTokenInfo":{"groupIdToken":{"idToken":"FAMILY","type":"Central"},"status":"Accepted"}}` {
		t.Errorf("2.0.1 listed: %s", got)
	}
	if got := callRaw(t, c201, "Authorize", `{"idToken":{"idToken":"OTHER","type":"ISO14443"}}`); got != `{"idTokenInfo":{"status":"Accepted"}}` {
		t.Errorf("2.0.1 unlisted: %s", got)
	}
}
