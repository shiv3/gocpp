package config

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// tariffValue is the --tariff-per-kwh flag: empty (off) or a price >= 0.
type tariffValue struct{ p **float64 }

func (v tariffValue) String() string {
	if v.p == nil || *v.p == nil {
		return ""
	}
	return strconv.FormatFloat(**v.p, 'f', -1, 64)
}

// Set parses the price. Empty switches totalCost off; anything else must be a
// finite number of at least 0.
func (v tariffValue) Set(s string) error {
	s = strings.TrimSpace(s)
	if s == "" {
		*v.p = nil
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) || f < 0 {
		return fmt.Errorf("%q is not a price of at least 0 (for example 0, 0.25)", s)
	}
	*v.p = &f
	return nil
}
