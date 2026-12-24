package config

import (
	"fmt"
	"slices"
	"strings"
)

// maxGroupID is the longest group id accepted: the 2.0.1 IdTokenType.idToken
// length (string[0..36]); 1.6 connections leave longer than 20 out.
const maxGroupID = 36

// idTokenGroupsValue is the --id-token-groups flag: "token=group,...".
type idTokenGroupsValue struct{ p *map[string]string }

func (v idTokenGroupsValue) String() string {
	if v.p == nil {
		return ""
	}
	parts := make([]string, 0, len(*v.p))
	for tok, g := range *v.p {
		parts = append(parts, tok+"="+g)
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

// Set parses the list. As in --id-token-statuses a token is everything before
// the last "=", matched case-insensitively. The group is kept as written; it
// must be 1 to 36 characters without "=" or ",". Empty entries, empty tokens
// or groups and tokens listed twice are errors.
func (v idTokenGroupsValue) Set(s string) error {
	out := map[string]string{}
	if strings.TrimSpace(s) != "" {
		for i, part := range strings.Split(s, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				return fmt.Errorf("entry %d is empty; expected token=group", i+1)
			}
			eq := strings.LastIndex(part, "=")
			if eq < 0 {
				return fmt.Errorf("entry %d has no \"=\"; expected token=group", i+1)
			}
			tok, group := strings.TrimSpace(part[:eq]), strings.TrimSpace(part[eq+1:])
			if tok == "" {
				return fmt.Errorf("entry %d has an empty token", i+1)
			}
			if group == "" || len(group) > maxGroupID {
				return fmt.Errorf("entry %d: the group must be 1 to %d characters", i+1, maxGroupID)
			}
			key := strings.ToLower(tok)
			if _, dup := out[key]; dup {
				return fmt.Errorf("entry %d lists a token already listed (tokens match case-insensitively)", i+1)
			}
			out[key] = group
		}
	}
	*v.p = out
	return nil
}
