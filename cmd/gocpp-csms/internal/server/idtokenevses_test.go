package server

import (
	"testing"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/config"
)

// TestIDTokenEVSEsOverTheWire checks --id-token-evses answers on 2.0.1 and
// 1.6 connections.
func TestIDTokenEVSEsOverTheWire(t *testing.T) {
	s := start(t, func(c *config.Config) {
		c.IDTokenEVSEs = map[string][]int{"tag-e12": {1, 2}, "tag-none": {}}
	})
	c16 := s.mustDial("CP16", "ocpp1.6", nil)
	c201 := s.mustDial("CP201", "ocpp2.0.1", nil)
	for _, c := range []struct{ tag, want string }{
		{"TAG-E12", `{"idTokenInfo":{"evseId":[1,2],"status":"Accepted"}}`},
		{"TAG-NONE", `{"idTokenInfo":{"status":"NotAtThisLocation"}}`},
		{"OTHER", `{"idTokenInfo":{"status":"Accepted"}}`},
	} {
		if got := callRaw(t, c201, "Authorize", `{"idToken":{"idToken":"`+c.tag+`","type":"ISO14443"}}`); got != c.want {
			t.Errorf("2.0.1 %s: %s", c.tag, got)
		}
	}
	if got := callRaw(t, c16, "Authorize", `{"idTag":"TAG-NONE"}`); got != `{"idTagInfo":{"status":"Accepted"}}` {
		t.Errorf("1.6: %s", got)
	}
}
