package codec

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMarshalUnmarshal(t *testing.T) {
	type x struct {
		A string `json:"a"`
	}
	b, err := Marshal(x{A: "hello"})
	require.NoError(t, err)
	require.JSONEq(t, `{"a":"hello"}`, string(b))

	var got x
	require.NoError(t, Unmarshal(b, &got))
	require.Equal(t, "hello", got.A)
}
func TestUnmarshalIntegralFloatForInt(t *testing.T) {
	var v struct {
		N int64   `json:"n"`
		F float64 `json:"f"`
		S string  `json:"s"`
	}
	if err := Unmarshal([]byte(`{"n":20000.0,"f":1.5,"s":"1.0 \"2.0\""}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.N != 20000 || v.F != 1.5 || v.S != `1.0 "2.0"` {
		t.Fatalf("got %+v", v)
	}
	if err := Unmarshal([]byte(`{"n":2e4}`), &v); err != nil || v.N != 20000 {
		t.Fatalf("exponent: %v %+v", err, v)
	}
	if err := Unmarshal([]byte(`{"n":1.5}`), &v); err == nil {
		t.Fatal("fractional value must still be rejected")
	}
	if err := Unmarshal([]byte(`{"n":"x"}`), &v); err == nil {
		t.Fatal("string for int must still be rejected")
	}
}

// Integrality is exact: numbers a float64 rounds to an integer are not
// integers, and integral values beyond 2^53 still decode.
func TestUnmarshalIntegralIsExact(t *testing.T) {
	var v struct {
		N int64 `json:"n"`
	}
	for _, s := range []string{"1.0000000000000000001", "0.99999999999999999999", "1e-400", "12e-1", "1.5e-9223372036854775808"} {
		if err := Unmarshal([]byte(`{"n":`+s+`}`), &v); err == nil {
			t.Errorf("%s decoded as %d, want an error", s, v.N)
		}
	}
	for s, want := range map[string]int64{
		"100e-2": 1, "-0.0": 0, "0e99999999999999999999": 0, "9007199254740993.0": 9007199254740993,
		"-9223372036854775808.0": -9223372036854775808, "1.5e1": 15,
	} {
		v.N = -1
		if err := Unmarshal([]byte(`{"n":`+s+`}`), &v); err != nil || v.N != want {
			t.Errorf("%s: got %d, %v; want %d", s, v.N, err, want)
		}
	}
}
