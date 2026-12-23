package types_test

import (
	"encoding"
	"encoding/json"
	"testing"

	"github.com/shiv3/gocpp/core/types"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

var (
	_ encoding.TextMarshaler   = types.Decimal{}
	_ encoding.TextUnmarshaler = (*types.Decimal)(nil)
)

func TestDecimalConstructors(t *testing.T) {
	require.Equal(t, "32.5", types.RequireFromString("32.5").String())
	require.Equal(t, "7", types.NewFromInt(7).String())
	require.Equal(t, "0.1", types.NewFromFloat(0.1).String(), "the shortest representation of the float")
	require.True(t, types.New(decimal.NewFromInt(3)).Equal(types.NewFromInt(3).Decimal))
	require.True(t, types.NewFromInt(5).Shopspring().Equal(decimal.NewFromInt(5)))

	d, err := types.NewFromString("-0.000125")
	require.NoError(t, err)
	require.Equal(t, "-0.000125", d.String())
	_, err = types.NewFromString("not a number")
	require.Error(t, err)
	require.Panics(t, func() { types.RequireFromString("x") })
}

// Decimal is the Go type of an OCPP JSON Schema "number": it always marshals
// to an unquoted JSON number and reads a number or, leniently, a quoted one.
func TestDecimalJSON(t *testing.T) {
	type wrap struct {
		V types.Decimal  `json:"v"`
		P *types.Decimal `json:"p,omitempty"`
	}
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"integer", `{"v": 12}`, "12", false},
		{"fraction keeps its digits", `{"v": 32.500}`, "32.5", false},
		{"negative", `{"v": -1.25}`, "-1.25", false},
		{"exponent", `{"v": 1.5e2}`, "150", false},
		{"quoted number is accepted", `{"v": "7.25"}`, "7.25", false},
		{"null leaves the zero value", `{"v": null}`, "0", false},
		{"whitespace around the token", `{"v":   3  }`, "3", false},
		{"not numeric", `{"v": "abc"}`, "", true},
		{"boolean", `{"v": true}`, "", true},
		{"object", `{"v": {}}`, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var w wrap
			err := json.Unmarshal([]byte(tc.in), &w)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, w.V.String())
		})
	}

	out, err := json.Marshal(wrap{V: types.RequireFromString("32.5"), P: ptr(types.NewFromInt(2))})
	require.NoError(t, err)
	require.JSONEq(t, `{"v":32.5,"p":2}`, string(out))
	require.Contains(t, string(out), `"v":32.5`, "never quoted")

	// A lossless round trip for a value a float64 cannot hold.
	big := types.RequireFromString("12345678901234567890.123456789")
	b, err := json.Marshal(big)
	require.NoError(t, err)
	require.Equal(t, "12345678901234567890.123456789", string(b))
	var back types.Decimal
	require.NoError(t, json.Unmarshal(b, &back))
	require.True(t, back.Equal(big.Decimal))
}

func ptr[T any](v T) *T { return &v }

func TestDecimalText(t *testing.T) {
	b, err := types.RequireFromString("0.5").MarshalText()
	require.NoError(t, err)
	require.Equal(t, "0.5", string(b))

	var d types.Decimal
	require.NoError(t, d.UnmarshalText([]byte("-4.75")))
	require.Equal(t, "-4.75", d.String())
	require.Error(t, d.UnmarshalText([]byte("")), "an empty text is not a number")
	require.Error(t, d.UnmarshalText([]byte("1,5")))
	require.Equal(t, "-4.75", d.String(), "a failed parse leaves the value unchanged")

	// Used as a map key / text field by encoding/json.
	m := map[types.Decimal]int{}
	_ = m
	type s struct {
		K map[string]types.Decimal `json:"k"`
	}
	var got s
	require.NoError(t, json.Unmarshal([]byte(`{"k":{"a":1.5}}`), &got))
	require.Equal(t, "1.5", got.K["a"].String())
}
