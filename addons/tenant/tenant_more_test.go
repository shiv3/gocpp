package tenant

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/storage"
	"github.com/shiv3/gocpp/core/storage/memory"
)

func TestFromPathPrefixTable(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		index  int
		want   string
		wantOK bool
	}{
		{"first segment", "/acme/CP_1", 0, "acme", true},
		{"second segment", "/ocpp/acme/CP_1", 1, "acme", true},
		{"trailing slash trimmed", "/ocpp/acme/", 1, "acme", true},
		{"index past end", "/ocpp/acme", 2, "", false},
		{"negative index", "/ocpp/acme", -1, "", false},
		{"root path", "/", 0, "", false},
		{"empty path", "", 0, "", false},
		{"empty middle segment", "/ocpp//CP_1", 1, "", false},
		{"blank segment", "/ocpp/%20/CP_1", 1, "", false},
		{"segment is trimmed", "/ocpp/ acme /CP_1", 1, "acme", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := &http.Request{URL: &url.URL{Path: tc.path}}
			if tc.name == "blank segment" {
				r.URL.Path = "/ocpp/ /CP_1"
			}
			got, ok := FromPathPrefix(tc.index)(r)
			if got != tc.want || ok != tc.wantOK {
				t.Fatalf("got %q,%v want %q,%v", got, ok, tc.want, tc.wantOK)
			}
		})
	}
	if _, ok := FromPathPrefix(0)(nil); ok {
		t.Fatal("nil request must fail")
	}
	if _, ok := FromPathPrefix(0)(&http.Request{}); ok {
		t.Fatal("request without URL must fail")
	}
}

func TestFromHeaderTable(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Tenant", "  globex ")
	req.Header.Set("X-Blank", "   ")
	tests := []struct {
		name, header, want string
		ok                 bool
		req                *http.Request
	}{
		{"present and trimmed", "X-Tenant", "globex", true, req},
		{"lookup is case-insensitive", "x-tenant", "globex", true, req},
		{"missing header", "X-Other", "", false, req},
		{"blank value", "X-Blank", "", false, req},
		{"empty header name", "", "", false, req},
		{"nil request", "X-Tenant", "", false, nil},
	}
	for _, tc := range tests {
		got, ok := FromHeader(tc.header)(tc.req)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: got %q,%v want %q,%v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestManagerSameTenantSharesStoresAndZeroValueWorks(t *testing.T) {
	ctx := context.Background()
	for name, m := range map[string]*Manager{"NewManager": NewManager(), "zero value": {}} {
		t.Run(name, func(t *testing.T) {
			r1, tx1, c1 := m.For("acme")
			r2, tx2, c2 := m.For("acme")
			if r1 != r2 || tx1 != tx2 || c1 != c2 {
				t.Fatal("For must return the same stores for the same tenant")
			}
			r3, tx3, c3 := m.For("globex")
			if r1 == r3 || tx1 == tx3 || c1 == c3 {
				t.Fatal("different tenants must not share stores")
			}
			must(t, c1.Put(ctx, "CP", "k", "v"))
			if _, ok, _ := c3.Get(ctx, "CP", "k"); ok {
				t.Fatal("config leaked across tenants")
			}
		})
	}
}

// globalMapRegistry keeps global routes in a map; the in-memory registry in the
// gocpp release this module pins treats global routes as no-ops.
type globalMapRegistry struct {
	storage.ConnectionRegistry
	routes map[string]string
}

func newGlobalMapRegistry() *globalMapRegistry {
	return &globalMapRegistry{ConnectionRegistry: memory.NewConnectionRegistry(), routes: map[string]string{}}
}

func (r *globalMapRegistry) PutGlobal(_ context.Context, cp, inst string) error {
	r.routes[cp] = inst
	return nil
}

func (r *globalMapRegistry) LookupGlobal(_ context.Context, cp string) (string, bool, error) {
	v, ok := r.routes[cp]
	return v, ok, nil
}

func (r *globalMapRegistry) DeleteGlobal(_ context.Context, cp string) error {
	delete(r.routes, cp)
	return nil
}

func TestNamespaceKeysCannotCollideAcrossTenants(t *testing.T) {
	// The tenant id is length-prefixed, so a tenant whose id looks like
	// another tenant's id plus a charge point cannot read that tenant's keys.
	ctx := context.Background()
	base := newGlobalMapRegistry()
	a := NewNamespacedConnectionRegistry("a", base)
	ab := NewNamespacedConnectionRegistry("a:1:b", base)
	must(t, a.PutGlobal(ctx, "b:x", "inst-a"))
	must(t, ab.PutGlobal(ctx, "x", "inst-ab"))
	if id, ok, _ := a.LookupGlobal(ctx, "b:x"); !ok || id != "inst-a" {
		t.Fatalf("a lookup = %q %v", id, ok)
	}
	if id, ok, _ := ab.LookupGlobal(ctx, "x"); !ok || id != "inst-ab" {
		t.Fatalf("ab lookup = %q %v", id, ok)
	}
	if got := newNamespace("ab").wrap("c"); got != "2:ab:c" {
		t.Fatalf("wrap = %q", got)
	}
	if _, ok := newNamespace("a").unwrap("2:ab:c"); ok {
		t.Fatal("unwrap must reject another tenant's key")
	}
}

func TestNamespacedRegistryGlobalRoutesAndDeletes(t *testing.T) {
	ctx := context.Background()
	base := newGlobalMapRegistry()
	acme := NewNamespacedConnectionRegistry("acme", base)
	globex := NewNamespacedConnectionRegistry("globex", base)

	must(t, acme.PutGlobal(ctx, "CP_1", "inst-1"))
	if _, ok, err := globex.LookupGlobal(ctx, "CP_1"); ok || err != nil {
		t.Fatalf("globex must not see acme route: %v %v", ok, err)
	}
	if id, ok, _ := acme.LookupGlobal(ctx, "CP_1"); !ok || id != "inst-1" {
		t.Fatalf("acme route = %q %v", id, ok)
	}
	must(t, globex.DeleteGlobal(ctx, "CP_1"))
	if _, ok, _ := acme.LookupGlobal(ctx, "CP_1"); !ok {
		t.Fatal("globex delete removed acme route")
	}
	must(t, acme.DeleteGlobal(ctx, "CP_1"))
	if _, ok, _ := acme.LookupGlobal(ctx, "CP_1"); ok {
		t.Fatal("route still present after delete")
	}

	must(t, acme.PutLocal(ctx, "CP_1", &fakeConn{id: "c"}))
	must(t, globex.DeleteLocal(ctx, "CP_1"))
	if _, ok := acme.GetLocal("CP_1"); !ok {
		t.Fatal("globex delete removed acme local connection")
	}
	must(t, acme.DeleteLocal(ctx, "CP_1"))
	if _, ok := acme.GetLocal("CP_1"); ok {
		t.Fatal("local connection still present after delete")
	}
}

func TestNamespacedRangeLocalFiltersAndStops(t *testing.T) {
	ctx := context.Background()
	base := memory.NewConnectionRegistry()
	acme := NewNamespacedConnectionRegistry("acme", base)
	globex := NewNamespacedConnectionRegistry("globex", base)
	for _, id := range []string{"CP_1", "CP_2", "CP_3"} {
		must(t, acme.PutLocal(ctx, id, &fakeConn{id: id}))
	}
	must(t, globex.PutLocal(ctx, "CP_9", &fakeConn{id: "CP_9"}))
	// A raw, un-namespaced entry in the shared backend is invisible to tenants.
	must(t, base.PutLocal(ctx, "raw", &fakeConn{id: "raw"}))

	seen := map[string]bool{}
	acme.RangeLocal(func(id string, _ storage.LiveConn) bool { seen[id] = true; return true })
	if len(seen) != 3 || !seen["CP_1"] || !seen["CP_2"] || !seen["CP_3"] {
		t.Fatalf("acme range = %v", seen)
	}
	n := 0
	acme.RangeLocal(func(string, storage.LiveConn) bool { n++; return false })
	if n != 1 {
		t.Fatalf("callback ran %d times after returning false", n)
	}
}

func TestNamespacedTransactionStoreUpdateAndErrors(t *testing.T) {
	ctx := context.Background()
	backing := memory.NewTransactionStore()
	acme := NewNamespacedTransactionStore("acme", backing)
	globex := NewNamespacedTransactionStore("globex", backing)
	now := time.Now()
	must(t, acme.Begin(ctx, storage.Transaction{ID: "tx", CPID: "CP", StartedAt: now, Status: storage.TransactionActive}))

	meter := 55
	must(t, acme.Update(ctx, "tx", storage.TransactionMutation{MeterValue: &meter}))
	got, err := acme.Get(ctx, "tx")
	must(t, err)
	if got.ID != "tx" || got.CPID != "CP" {
		t.Fatalf("ids not restored: %+v", got)
	}

	// Another tenant addressing the same public id reaches nothing.
	if _, err := globex.Get(ctx, "tx"); err == nil {
		t.Fatal("globex Get of acme transaction must fail")
	}
	if err := globex.Update(ctx, "tx", storage.TransactionMutation{MeterValue: &meter}); err == nil {
		t.Fatal("globex Update of acme transaction must fail")
	}
	if err := globex.End(ctx, "tx", storage.TransactionEnd{}); err == nil {
		t.Fatal("globex End of acme transaction must fail")
	}
	if act, err := acme.ListActive(ctx, "CP"); err != nil || len(act) != 1 {
		t.Fatalf("acme ListActive = %v %v", act, err)
	}
	if act, _ := globex.ListActive(ctx, "CP"); len(act) != 0 {
		t.Fatalf("globex ListActive = %v", act)
	}
}

type errTxStore struct{ storage.TransactionStore }

var errBackend = errors.New("backend down")

func (errTxStore) ListActive(context.Context, string) ([]storage.Transaction, error) {
	return nil, errBackend
}
func (errTxStore) Get(context.Context, string) (storage.Transaction, error) {
	return storage.Transaction{ID: "raw", CPID: "raw"}, errBackend
}

func TestNamespacedTransactionStorePropagatesBackendErrors(t *testing.T) {
	s := NewNamespacedTransactionStore("acme", errTxStore{})
	if txs, err := s.ListActive(context.Background(), "CP"); !errors.Is(err, errBackend) || txs != nil {
		t.Fatalf("ListActive = %v %v", txs, err)
	}
	if tx, err := s.Get(context.Background(), "x"); !errors.Is(err, errBackend) || tx.ID != "" {
		t.Fatalf("Get = %+v %v; backend value must not leak with an error", tx, err)
	}
}

func TestNamespacedConfigStoreListDeleteAndIsolation(t *testing.T) {
	ctx := context.Background()
	base := memory.NewConfigStore()
	acme := NewNamespacedConfigStore("acme", base)
	globex := NewNamespacedConfigStore("globex", base)
	must(t, acme.Put(ctx, "CP", "a", "1"))
	must(t, acme.Put(ctx, "CP", "b", "2"))
	must(t, globex.Put(ctx, "CP", "a", "9"))

	list, err := acme.List(ctx, "CP")
	must(t, err)
	if len(list) != 2 || list["a"] != "1" || list["b"] != "2" {
		t.Fatalf("acme list = %v", list)
	}
	must(t, acme.Delete(ctx, "CP", "a"))
	if _, ok, _ := acme.Get(ctx, "CP", "a"); ok {
		t.Fatal("deleted key still present")
	}
	if v, ok, _ := globex.Get(ctx, "CP", "a"); !ok || v != "9" {
		t.Fatalf("globex value = %q %v after acme delete", v, ok)
	}
}

func TestConstructorsRejectNilBackends(t *testing.T) {
	for name, fn := range map[string]func(){
		"registry": func() { NewNamespacedConnectionRegistry("t", nil) },
		"tx":       func() { NewNamespacedTransactionStore("t", nil) },
		"config":   func() { NewNamespacedConfigStore("t", nil) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: expected panic on nil backend", name)
				}
			}()
			fn()
		}()
	}
}
