package ocppj

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

// OCPP 2.0.1 Part 4 §4.2.3 Table 7 and OCPP-J 1.6 §4.2.3: errorDescription is
// string[255]. Every CALLERROR and CALLRESULTERROR description is cut to 255
// bytes on a character boundary.
func TestEncodeCallError_BoundsTheDescription(t *testing.T) {
	long := strings.Repeat("a", 254) + "éé" // 254 + 2*2 bytes
	for _, enc := range []func(string, string, string, []byte) ([]byte, error){EncodeCallError, EncodeCallResultError} {
		raw, err := enc("id", "GenericError", long, nil)
		require.NoError(t, err)
		var f []json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &f))
		var desc string
		require.NoError(t, json.Unmarshal(f[3], &desc))
		require.LessOrEqual(t, len(desc), 255)
		require.True(t, utf8.ValidString(desc))
		require.Equal(t, strings.Repeat("a", 254), desc, "the two-byte character that would cross 255 is dropped")
	}
	raw, err := EncodeCallError("id", "GenericError", "short", nil)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"short"`)
}
