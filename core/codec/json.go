// Package codec is the internal JSON seam. It currently delegates to encoding/json;
// a faster library (sonic/go-json) can be swapped here behind a build tag if
// profiling justifies it (spec OQ-04). Hot-path call sites use this package rather
// than encoding/json directly so the implementation can change in one place.
package codec

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// Marshal serializes v to JSON.
func Marshal(v any) ([]byte, error) { return json.Marshal(v) }

// Unmarshal deserializes data into v. JSON Schema's "integer" type accepts any
// number with a zero fractional part, so a peer may legitimately send 20000.0
// or 2e4 for an integer field (EVerest's libocpp does) while encoding/json
// refuses to put it into an int. On that one failure the payload is retried
// with such numbers rewritten as plain integers; every other payload decodes
// exactly as encoding/json would.
func Unmarshal(data []byte, v any) error {
	err := json.Unmarshal(data, v)
	var ute *json.UnmarshalTypeError
	if err == nil || !errors.As(err, &ute) || !strings.HasPrefix(ute.Value, "number ") {
		return err
	}
	fixed, changed := integralNumbers(data)
	if !changed {
		return err
	}
	if err2 := json.Unmarshal(fixed, v); err2 != nil {
		return err // report the original, not an artefact of the rewrite
	}
	return nil
}

// integralNumbers rewrites every number token (outside strings) that has a
// fraction or exponent but an integral value within int64 range as an integer.
// Integrality is decided on the decimal digits, not on a float64 rounding of
// them: 1.0000000000000000001 and 1e-400 are not integers.
func integralNumbers(b []byte) ([]byte, bool) {
	out := make([]byte, 0, len(b))
	changed := false
	for i := 0; i < len(b); {
		c := b[i]
		switch {
		case c == '"':
			j := i + 1
			for j < len(b) && b[j] != '"' {
				if b[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(b) {
				j = len(b) - 1
			}
			out = append(out, b[i:j+1]...)
			i = j + 1
		case c == '-' || (c >= '0' && c <= '9'):
			j := i + 1
			for j < len(b) && (b[j] >= '0' && b[j] <= '9' || b[j] == '.' || b[j] == 'e' || b[j] == 'E' || b[j] == '+' || b[j] == '-') {
				j++
			}
			tok := string(b[i:j])
			if strings.ContainsAny(tok, ".eE") {
				if n, ok := integralValue(tok); ok {
					out = append(out, n...)
					changed = true
					i = j
					continue
				}
			}
			out = append(out, tok...)
			i = j
		default:
			out = append(out, c)
			i++
		}
	}
	return out, changed
}

// integralValue returns the decimal integer written by the JSON number tok when
// its exact value is an integer within int64 range.
func integralValue(tok string) (string, bool) {
	const maxExp = 1 << 20
	neg := strings.HasPrefix(tok, "-")
	if neg {
		tok = tok[1:]
	}
	mant, exp := tok, 0
	if k := strings.IndexAny(tok, "eE"); k >= 0 {
		e, err := strconv.Atoi(strings.TrimPrefix(tok[k+1:], "+"))
		if err != nil || e > maxExp || e < -maxExp {
			// 0 times any power of ten is 0; anything else is far outside int64
			// or not an integer (or a mantissa of a million digits, which is
			// left alone).
			if strings.Trim(strings.Replace(tok[:k], ".", "", 1), "0") != "" {
				return "", false
			}
			return "0", true
		}
		mant, exp = tok[:k], e
	}
	digits := mant
	if k := strings.IndexByte(mant, '.'); k >= 0 {
		digits = mant[:k] + mant[k+1:]
		exp -= len(mant) - k - 1
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return "0", true
	}
	if exp < 0 {
		if -exp > len(digits) || strings.Trim(digits[len(digits)+exp:], "0") != "" {
			return "", false
		}
		digits = digits[:len(digits)+exp]
	} else {
		if len(digits)+exp > 19 {
			return "", false
		}
		digits += strings.Repeat("0", exp)
	}
	if neg {
		digits = "-" + digits
	}
	if _, err := strconv.ParseInt(digits, 10, 64); err != nil {
		return "", false
	}
	return digits, true
}
