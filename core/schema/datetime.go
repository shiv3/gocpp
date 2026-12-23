package schema

import (
	"errors"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// dateTimeFormat replaces the library's "date-time" format check. The library
// reads each time field with strconv.Atoi, so it accepts signed or one-digit
// fields such as "2026-01-01T+0:00:00Z" that RFC 3339 section 5.6 does not
// (time-hour = 2DIGIT) and that the generated message types, which decode
// into time.Time, then refuse.
//
// The check is the RFC 3339 date-time grammar intersected with what
// time.Parse(time.RFC3339Nano) reads, so a value strict validation accepts
// always decodes into the generated types and is never rewritten by lenient
// mode. Within the grammar that leaves out a lower-case "t" or "z" and a leap
// second (":60"), which Go's parser does not read; lenient mode repairs the
// lower-case forms.
var dateTimeFormat = &jsonschema.Format{Name: "date-time", Validate: validateDateTime}

var errDateTime = errors.New("not an RFC 3339 date-time")

func validateDateTime(v any) error {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	if !rfc3339Grammar(s) {
		return errDateTime
	}
	if _, err := time.Parse(time.RFC3339Nano, s); err != nil {
		return errDateTime
	}
	return nil
}

// rfc3339Grammar reports whether s matches RFC 3339 section 5.6 date-time with
// upper-case "T" and "Z" and in-range fields (day-of-month validity is left to
// time.Parse):
//
//	full-date "T" time-hour ":" time-minute ":" time-second ["." 1*DIGIT] ("Z" / ("+" / "-") time-hour ":" time-minute)
func rfc3339Grammar(s string) bool {
	// yyyy-mm-ddThh:mm:ss is 19 bytes, the shortest offset is "Z".
	if len(s) < 20 {
		return false
	}
	if s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' {
		return false
	}
	fields := [...]struct {
		at, max int
	}{{0, 9999}, {5, 12}, {8, 31}, {11, 23}, {14, 59}, {17, 59}}
	for _, f := range fields {
		n := 2
		if f.at == 0 {
			n = 4
		}
		val, ok := digits(s[f.at : f.at+n])
		if !ok || val > f.max {
			return false
		}
	}
	if m, _ := digits(s[5:7]); m == 0 {
		return false
	}
	if d, _ := digits(s[8:10]); d == 0 {
		return false
	}
	rest := s[19:]
	if len(rest) > 0 && rest[0] == '.' {
		i := 1
		for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
			i++
		}
		if i == 1 {
			return false
		}
		rest = rest[i:]
	}
	if rest == "Z" {
		return true
	}
	if len(rest) != 6 || (rest[0] != '+' && rest[0] != '-') || rest[3] != ':' {
		return false
	}
	h, ok1 := digits(rest[1:3])
	m, ok2 := digits(rest[4:6])
	return ok1 && ok2 && h <= 23 && m <= 59
}

// digits parses s as unsigned decimal digits only.
func digits(s string) (int, bool) {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}
