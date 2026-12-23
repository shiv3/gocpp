package schema_test

import (
	"testing"

	"github.com/shiv3/gocpp/core/schema"
	v16schemas "github.com/shiv3/gocpp/v16/schemas"
	"github.com/stretchr/testify/require"
)

// A payload is one JSON value (OCPP-J 1.6 §4.1.2, 2.0.1 Part 4 §4.1.2: the message
// is valid JSON). Bytes after that value must be rejected in strict and lenient
// mode, also when they are themselves valid JSON.
func TestValidatorRejectsTrailingBytes(t *testing.T) {
	v, err := schema.New(v16schemas.FS, "BootNotification.json")
	require.NoError(t, err)
	hb, err := schema.New(v16schemas.FS, "Heartbeat.json")
	require.NoError(t, err)

	const ok = `{"chargePointVendor":"X","chargePointModel":"Y"}`
	require.NoError(t, v.Validate([]byte(ok+" \n")))
	_, _, err = v.ValidateLenient([]byte(" " + ok + "\t"))
	require.NoError(t, err)

	for _, tail := range []string{" garbage", `{"b":2}`, "]", "}", ",", " 1", "null"} {
		raw := []byte(ok + tail)
		require.Error(t, v.Validate(raw), "strict %q", raw)
		_, _, err := v.ValidateLenient(raw)
		require.Error(t, err, "lenient %q", raw)
		_, _, err = v.ValidateLenientWith(raw, schema.LenientOptions{})
		require.Error(t, err, "lenient with %q", raw)

		e := []byte("{}" + tail)
		require.Error(t, hb.Validate(e), "strict %q", e)
		_, _, err = hb.ValidateLenient(e)
		require.Error(t, err, "lenient %q", e)
	}
}
