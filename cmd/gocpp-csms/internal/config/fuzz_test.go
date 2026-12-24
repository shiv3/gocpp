package config

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/actions"
)

// FuzzIDTokenStatuses: whatever --id-token-statuses accepts maps lower-cased,
// non-empty tokens to known statuses, and String renders a value that parses
// back to the same map.
func FuzzIDTokenStatuses(f *testing.F) {
	for _, s := range []string{
		"", " ", "TAG-INV=Invalid,TAG-EXP=Expired", "a=b=Invalid", "A=Invalid,a=Blocked",
		"=Invalid", "x=", "x=Nope", " x = Accepted ,y=ConcurrentTx", ",", "x=Invalid,",
		"\u212a=Invalid", "İ=Blocked",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		var m map[string]string
		v := idTokenStatusesValue{&m}
		if err := v.Set(s); err != nil {
			return
		}
		for tok, st := range m {
			if tok == "" || tok != strings.ToLower(tok) || strings.ContainsRune(tok, ',') {
				t.Fatalf("Set(%q): bad token %q", s, tok)
			}
			known := false
			for _, ver := range actions.Versions {
				known = known || actions.AuthStatusValid(ver, st)
			}
			if !known {
				t.Fatalf("Set(%q): unknown status %q", s, st)
			}
		}
		var back map[string]string
		if err := (idTokenStatusesValue{&back}).Set(v.String()); err != nil {
			t.Fatalf("Set(%q) then String %q does not parse: %v", s, v.String(), err)
		}
		if !maps.Equal(m, back) {
			t.Fatalf("Set(%q) = %v, String %q parses to %v", s, m, v.String(), back)
		}
	})
}

// FuzzVersions: --versions yields known versions without duplicates, and
// String parses back to the same list.
func FuzzVersions(f *testing.F) {
	for _, s := range []string{"", "2.1,2.0.1,1.6", "1.6,1.6", " 2.1 ,", "1.7", ",,"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		var l []string
		v := versionsValue{&l}
		if err := v.Set(s); err != nil {
			return
		}
		seen := map[string]bool{}
		for _, x := range l {
			if _, ok := Subprotocol(x); !ok || seen[x] {
				t.Fatalf("Set(%q) = %q", s, l)
			}
			seen[x] = true
		}
		var back []string
		if err := (versionsValue{&back}).Set(v.String()); err != nil || !slices.Equal(l, back) {
			t.Fatalf("Set(%q) = %q, String %q parses to %q (%v)", s, l, v.String(), back, err)
		}
	})
}
