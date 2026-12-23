package schema_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/schema"
	v16schemas "github.com/shiv3/gocpp/v16/schemas"
	"github.com/stretchr/testify/require"
)

// TestValidator_DateTimeFormat pins the strict "date-time" check to RFC 3339
// section 5.6, limited to what the generated types (time.Time) decode.
func TestValidator_DateTimeFormat(t *testing.T) {
	v, err := schema.New(v16schemas.FS, "HeartbeatResponse.json")
	require.NoError(t, err)
	cases := []struct {
		in string
		ok bool
	}{
		{"2026-01-01T00:00:00Z", true},
		{"2026-01-01T00:00:00.5Z", true},
		{"2019-04-12T23:20:50.52Z", true},
		{"2019-12-19T16:39:57+01:00", true},
		{"2026-01-01T00:00:00-00:00", true},
		{"0000-01-01T00:00:00.000Z", true},
		{"2026-01-01T00:00:00.123456789Z", true},

		{"2026-01-01T+0:00:00Z", false}, // signed hour (fuzz find)
		{"2026-01-01T-0:00:00Z", false},
		{"2026-01-01T0:00:00Z", false}, // one-digit hour
		{"2026-01-01T00:+0:00Z", false},
		{"2026-01-01T00:00:+0Z", false},
		{"2026-01-01T00:00:00+0:00", false},
		{"2026-01-01T00:00:00+00:+0", false},
		{"2026-01-01T00:00:00+24:00", false},
		{"2026-01-01T00:00:00+0000", false},
		{"2026-01-01T00:00:00,5Z", false},
		{"2026-01-01T00:00:00.Z", false},
		{"2026-01-01T00:00:00", false},
		{"2026-01-01 00:00:00Z", false},
		{"2026-02-30T00:00:00Z", false},
		{"2026-13-01T00:00:00Z", false},
		{"2026-00-01T00:00:00Z", false},
		{"2026-01-01T24:00:00Z", false},
		{"2026-01-01T23:59:60Z", false},     // leap second: time.Time cannot hold it
		{"2026-01-01t00:00:00Z", false},     // lower case: lenient mode repairs it
		{"0000-01-01T00:00:00.000z", false}, // fuzz find
	}
	for _, c := range cases {
		raw, _ := json.Marshal(map[string]string{"currentTime": c.in})
		err := v.Validate(raw)
		if c.ok {
			require.NoError(t, err, c.in)
			_, perr := time.Parse(time.RFC3339Nano, c.in)
			require.NoError(t, perr, c.in)
		} else {
			require.Error(t, err, c.in)
		}
	}
}

// A lower-case designator is outside what strict accepts, and lenient mode
// repairs it to the upper-case form instead of rejecting the message.
func TestValidator_DateTimeLowerCaseRepairedByLenient(t *testing.T) {
	v, err := schema.New(v16schemas.FS, "HeartbeatResponse.json")
	require.NoError(t, err)
	out, soft, err := v.ValidateLenient([]byte(`{"currentTime":"0000-01-01T00:00:00.000z"}`))
	require.NoError(t, err)
	require.NotEmpty(t, soft)
	require.JSONEq(t, `{"currentTime":"0000-01-01T00:00:00.000Z"}`, string(out))
}
