package codec

import (
	"math/big"
	"regexp"
	"strings"
	"testing"
)

// numberLiteral is the JSON number grammar (RFC 8259 §6).
var numberLiteral = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

// FuzzUnmarshalIntegral checks the integral-number retry of Unmarshal against
// exact rational arithmetic: an integer field only ever receives the exact value
// of the JSON number, and a number with an integral value inside the float64
// exact range always decodes.
func FuzzUnmarshalIntegral(f *testing.F) {
	for _, s := range []string{
		"0", "-0", "1", "20000.0", "2e4", "2E+4", "1.5", "-1.0", "0.1e1", "1e-400",
		"1.0000000000000000001", "0.99999999999999999999", "9007199254740993.0",
		"9007199254740992.0", "1e20", "-9223372036854775808.0", "123456789012345678e-2",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, tok string) {
		// Only a single JSON number literal (JSON whitespace around it is
		// fine): anything else could also make a valid document, such as
		// `1,"x":2`.
		if !numberLiteral.MatchString(strings.Trim(tok, " \t\r\n")) {
			return
		}
		doc := []byte(`{"f":1.25,"s":"2.0","n":` + tok + `}`)
		var want big.Rat
		if _, ok := want.SetString(strings.Trim(tok, " \t\r\n")); !ok {
			t.Fatalf("valid JSON number %q not parsed by big.Rat", tok)
		}
		var v struct {
			F float64 `json:"f"`
			S string  `json:"s"`
			N int64   `json:"n"`
		}
		err := Unmarshal(doc, &v)
		limit := new(big.Rat).SetInt64(1 << 53)
		abs := new(big.Rat).Abs(&want)
		if err != nil {
			if want.IsInt() && abs.Cmp(limit) < 0 {
				t.Fatalf("%q has integral value %s but Unmarshal fails: %v", tok, want.RatString(), err)
			}
			return
		}
		if !want.IsInt() || want.Num().Cmp(big.NewInt(v.N)) != 0 {
			t.Fatalf("%q (exact value %s) decoded into int64 %d", tok, want.RatString(), v.N)
		}
		if v.F != 1.25 || v.S != "2.0" {
			t.Fatalf("%q: other fields changed: %+v", tok, v)
		}
	})
}
