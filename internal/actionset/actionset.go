// Package actionset lists the actions each OCPP version defines, read from the
// version's embedded JSON schemas: every action has a response schema, named
// "<Action>Response.json" in all three schema sets.
package actionset

import (
	"io/fs"
	"strings"
	"sync"

	"github.com/shiv3/gocpp/core/ocppj"

	v16schemas "github.com/shiv3/gocpp/v16/schemas"
	v201schemas "github.com/shiv3/gocpp/v201/schemas"
	v21schemas "github.com/shiv3/gocpp/v21/schemas"
)

var (
	once sync.Once
	sets map[ocppj.Version]map[string]struct{}
)

func load() {
	sets = map[ocppj.Version]map[string]struct{}{
		ocppj.V16:  names(v16schemas.FS),
		ocppj.V201: names(v201schemas.FS),
		ocppj.V21:  names(v21schemas.FS),
	}
}

func names(fsys fs.FS) map[string]struct{} {
	out := map[string]struct{}{}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return out
	}
	for _, e := range entries {
		if a, ok := strings.CutSuffix(e.Name(), "Response.json"); ok && a != "" {
			out[a] = struct{}{}
		}
	}
	return out
}

// Known reports whether OCPP version v defines action. It has the signature of
// dispatcher.Config.KnownAction.
func Known(v ocppj.Version, action string) bool {
	once.Do(load)
	_, ok := sets[v][action]
	return ok
}
