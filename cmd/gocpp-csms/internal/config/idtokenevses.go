package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// idTokenEVSEsValue is the --id-token-evses flag: "token=1+2,token=none,...".
type idTokenEVSEsValue struct{ p *map[string][]int }

func (v idTokenEVSEsValue) String() string {
	if v.p == nil {
		return ""
	}
	parts := make([]string, 0, len(*v.p))
	for tok, evses := range *v.p {
		ids := "none"
		if len(evses) > 0 {
			s := make([]string, len(evses))
			for i, e := range evses {
				s[i] = strconv.Itoa(e)
			}
			ids = strings.Join(s, "+")
		}
		parts = append(parts, tok+"="+ids)
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

// Set parses the list. As in --id-token-statuses a token is everything before
// the last "=", matched case-insensitively. The value is "none" or EVSE ids
// (integers of at least 1, EVSE 0 being the whole station) joined by "+".
// Empty entries or tokens, other values, an id listed twice and tokens listed
// twice are errors.
func (v idTokenEVSEsValue) Set(s string) error {
	out := map[string][]int{}
	if strings.TrimSpace(s) != "" {
		for i, part := range strings.Split(s, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				return fmt.Errorf("entry %d is empty; expected token=evses", i+1)
			}
			eq := strings.LastIndex(part, "=")
			if eq < 0 {
				return fmt.Errorf("entry %d has no \"=\"; expected token=evses", i+1)
			}
			tok, val := strings.TrimSpace(part[:eq]), strings.TrimSpace(part[eq+1:])
			if tok == "" {
				return fmt.Errorf("entry %d has an empty token", i+1)
			}
			evses := []int{}
			if val != "none" {
				for _, f := range strings.Split(val, "+") {
					id, err := strconv.Atoi(strings.TrimSpace(f))
					if err != nil || id < 1 {
						return fmt.Errorf("entry %d: %q is not none or EVSE ids (1, 2, ...) joined by +", i+1, val)
					}
					if slices.Contains(evses, id) {
						return fmt.Errorf("entry %d lists EVSE %d twice", i+1, id)
					}
					evses = append(evses, id)
				}
			}
			key := strings.ToLower(tok)
			if _, dup := out[key]; dup {
				return fmt.Errorf("entry %d lists a token already listed (tokens match case-insensitively)", i+1)
			}
			out[key] = evses
		}
	}
	*v.p = out
	return nil
}
