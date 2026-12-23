package schema_test

import (
	"testing"
)

// Strict validation reads numbers exactly, as lenient validation does: a number
// that a float64 would round to an integer is not an integer. Strict and
// lenient agree on every case (FuzzValidatorInvariants: what strict accepts,
// lenient accepts).
func TestValidateNumbersExact(t *testing.T) {
	vs := payloadValidators(t)
	boot := vs[[2]string{"BootNotification", "response"}]
	meter := vs[[2]string{"MeterValues", "request"}]
	for _, c := range []struct {
		name string
		v    interface {
			Validate([]byte) error
			ValidateLenient([]byte) ([]byte, []string, error)
		}
		payload string
		ok      bool
	}{
		{"fraction below float64 precision", boot, `{"currentTime":"2026-01-01T00:00:00Z","interval":1.0000000000000000001,"status":"Accepted"}`, false},
		{"just below an integer", boot, `{"currentTime":"2026-01-01T00:00:00Z","interval":0.99999999999999999999,"status":"Accepted"}`, false},
		{"integral with fraction", boot, `{"currentTime":"2026-01-01T00:00:00Z","interval":300.0,"status":"Accepted"}`, true},
		{"integer", boot, `{"currentTime":"2026-01-01T00:00:00Z","interval":300,"status":"Accepted"}`, true},
		{"connectorId below float64 precision", meter, `{"connectorId":1.0000000000000000001,"meterValue":[{"timestamp":"2026-01-01T00:00:00Z","sampledValue":[{"value":"1"}]}]}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.v.Validate([]byte(c.payload)); (err == nil) != c.ok {
				t.Fatalf("Validate(%s) = %v, want ok=%v", c.payload, err, c.ok)
			}
			if _, _, err := c.v.ValidateLenient([]byte(c.payload)); (err == nil) != c.ok {
				t.Fatalf("ValidateLenient(%s) = %v, want ok=%v", c.payload, err, c.ok)
			}
		})
	}
}
