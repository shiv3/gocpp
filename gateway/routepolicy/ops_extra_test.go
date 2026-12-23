package routepolicy_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/storage"
	"github.com/shiv3/gocpp/core/storage/memory"
	"github.com/shiv3/gocpp/gateway/routepolicy"
	"github.com/stretchr/testify/require"
)

// noHistoryStore hides the PolicyHistory method of the wrapped store.
type noHistoryStore struct{ storage.PolicyStore }

// failingStore fails reads and/or writes.
type failingStore struct {
	storage.PolicyStore
	readErr, writeErr error
}

func (f failingStore) Policy(ctx context.Context) (uint64, []byte, error) {
	if f.readErr != nil {
		return 0, nil, f.readErr
	}
	return f.PolicyStore.Policy(ctx)
}

func (f failingStore) PutPolicy(ctx context.Context, p, r uint64, d []byte) (bool, error) {
	if f.writeErr != nil {
		return false, f.writeErr
	}
	return f.PolicyStore.PutPolicy(ctx, p, r, d)
}

func TestControllerCurrent(t *testing.T) {
	ctx := context.Background()
	store := memory.NewPolicyStore()
	ctl := routepolicy.Controller{Store: store}

	p, err := ctl.Current(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 0, p.Revision, "no stored policy reads as the zero policy")

	rev, err := ctl.Put(ctx, routepolicy.Policy{Default: "stable", Salt: "x"}, routepolicy.PutOptions{})
	require.NoError(t, err)
	p, err = ctl.Current(ctx)
	require.NoError(t, err)
	require.Equal(t, rev, p.Revision)
	require.Equal(t, "stable", p.Default)

	// the store's revision wins over a revision inside the document
	ok, err := store.PutPolicy(ctx, rev, rev+1, []byte(`{"revision": 99, "default": "x"}`))
	require.NoError(t, err)
	require.True(t, ok)
	p, err = ctl.Current(ctx)
	require.NoError(t, err)
	require.Equal(t, rev+1, p.Revision)

	ok, err = store.PutPolicy(ctx, rev+1, rev+2, []byte(`{"bogus": 1}`))
	require.NoError(t, err)
	require.True(t, ok)
	_, err = ctl.Current(ctx)
	require.ErrorContains(t, err, "stored revision 3")

	boom := errors.New("down")
	_, err = routepolicy.Controller{Store: failingStore{PolicyStore: store, readErr: boom}}.Current(ctx)
	require.ErrorIs(t, err, boom)
}

func TestControllerPutRules(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("write failed")
	tests := []struct {
		name    string
		store   func() storage.PolicyStore
		pol     routepolicy.Policy
		opts    routepolicy.PutOptions
		wantRev uint64
		errIs   error
		errText string
	}{
		{name: "invalid policy is refused before any write", store: func() storage.PolicyStore { return memory.NewPolicyStore() },
			pol: routepolicy.Policy{Rules: []routepolicy.Rule{{Name: "", Pool: "p"}}}, errText: "name is required"},
		{name: "caller revision above stored+1 is kept", store: func() storage.PolicyStore { return memory.NewPolicyStore() },
			pol: routepolicy.Policy{Revision: 7}, wantRev: 7},
		{name: "caller revision below stored+1 is raised", store: func() storage.PolicyStore {
			s := memory.NewPolicyStore()
			_, _ = s.PutPolicy(ctx, 0, 5, []byte(`{}`))
			return s
		}, pol: routepolicy.Policy{Revision: 2}, wantRev: 6},
		{name: "ExpectRev mismatch is a conflict", store: func() storage.PolicyStore {
			s := memory.NewPolicyStore()
			_, _ = s.PutPolicy(ctx, 0, 3, []byte(`{}`))
			return s
		}, pol: routepolicy.Policy{}, opts: routepolicy.PutOptions{ExpectRev: 2}, errIs: routepolicy.ErrConflict},
		{name: "ExpectRev match writes", store: func() storage.PolicyStore {
			s := memory.NewPolicyStore()
			_, _ = s.PutPolicy(ctx, 0, 3, []byte(`{}`))
			return s
		}, pol: routepolicy.Policy{}, opts: routepolicy.PutOptions{ExpectRev: 3}, wantRev: 4},
		{name: "store read error", store: func() storage.PolicyStore {
			return failingStore{PolicyStore: memory.NewPolicyStore(), readErr: boom}
		}, errIs: boom},
		{name: "store write error", store: func() storage.PolicyStore {
			return failingStore{PolicyStore: memory.NewPolicyStore(), writeErr: boom}
		}, errIs: boom},
		{name: "pool outside KnownPools", store: func() storage.PolicyStore { return memory.NewPolicyStore() },
			pol:  routepolicy.Policy{Default: "ghost"},
			opts: routepolicy.PutOptions{KnownPools: []string{"default"}}, errText: `pool "ghost"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rev, err := routepolicy.Controller{Store: tc.store()}.Put(ctx, tc.pol, tc.opts)
			switch {
			case tc.errIs != nil:
				require.ErrorIs(t, err, tc.errIs)
			case tc.errText != "":
				require.ErrorContains(t, err, tc.errText)
			default:
				require.NoError(t, err)
				require.Equal(t, tc.wantRev, rev)
			}
		})
	}
}

func TestControllerPutWritesIgnoreHoldAndRegistryError(t *testing.T) {
	ctx := context.Background()
	store := memory.NewPolicyStore()
	ctl := routepolicy.Controller{Store: store}
	rev, err := ctl.Put(ctx, canaryPolicy(0, nil), routepolicy.PutOptions{IgnoreHold: true})
	require.NoError(t, err)
	p, err := ctl.Current(ctx)
	require.NoError(t, err)
	require.Equal(t, rev, p.Revision)
	require.True(t, p.IgnoreHold, "IgnoreHold must be stored in the document")

	boom := errors.New("registry down")
	_, err = routepolicy.Controller{Store: store, Registry: failingRegistry{SessionRegistry: memory.NewSessionRegistry(), err: boom}}.
		Put(ctx, canaryPolicy(0, nil), routepolicy.PutOptions{})
	require.ErrorIs(t, err, boom)
	// no rules: the registry is not consulted at all
	_, err = routepolicy.Controller{Store: store, Registry: failingRegistry{SessionRegistry: memory.NewSessionRegistry(), err: boom}}.
		Put(ctx, routepolicy.Policy{}, routepolicy.PutOptions{})
	require.NoError(t, err)
}

type failingRegistry struct {
	storage.SessionRegistry
	err error
}

func (f failingRegistry) Gateways(context.Context) ([]storage.GatewayInfo, error) { return nil, f.err }

func TestCheckCapabilities(t *testing.T) {
	gw := func(id, caps string) storage.GatewayInfo {
		return storage.GatewayInfo{ID: id, Labels: map[string]string{"caps": caps}}
	}
	require.NoError(t, routepolicy.CheckCapabilities(nil))
	require.NoError(t, routepolicy.CheckCapabilities([]storage.GatewayInfo{gw("a", "attrs.set, route.v1"), gw("b", "route.v1")}))
	err := routepolicy.CheckCapabilities([]storage.GatewayInfo{gw("zz", ""), gw("aa", "attrs.set"), gw("ok", "route.v1"), {ID: "nolabels"}})
	require.ErrorContains(t, err, "aa, nolabels, zz", "missing gateways are listed sorted")
}

func TestControllerRollback(t *testing.T) {
	ctx := context.Background()
	put := func(ctl routepolicy.Controller, def string) uint64 {
		rev, err := ctl.Put(ctx, routepolicy.Policy{Default: def}, routepolicy.PutOptions{})
		require.NoError(t, err)
		return rev
	}

	t.Run("store without history", func(t *testing.T) {
		_, _, err := routepolicy.Controller{Store: noHistoryStore{memory.NewPolicyStore()}}.Rollback(ctx, 0)
		require.ErrorContains(t, err, "keeps no history")
	})
	t.Run("nothing stored", func(t *testing.T) {
		_, _, err := routepolicy.Controller{Store: memory.NewPolicyStore()}.Rollback(ctx, 0)
		require.ErrorContains(t, err, "no policy stored")
	})
	t.Run("only one revision", func(t *testing.T) {
		ctl := routepolicy.Controller{Store: memory.NewPolicyStore()}
		put(ctl, "a")
		_, _, err := ctl.Rollback(ctx, 0)
		require.ErrorContains(t, err, "no earlier revision")
	})
	t.Run("previous revision by default", func(t *testing.T) {
		ctl := routepolicy.Controller{Store: memory.NewPolicyStore()}
		r1 := put(ctl, "a")
		put(ctl, "b")
		newRev, restored, err := ctl.Rollback(ctx, 0)
		require.NoError(t, err)
		require.Equal(t, r1, restored)
		require.EqualValues(t, 3, newRev, "a rollback is a new, higher revision")
		p, err := ctl.Current(ctx)
		require.NoError(t, err)
		require.Equal(t, "a", p.Default)
		require.True(t, p.IgnoreHold, "rollback must ignore hold so sessions move back at once")
	})
	t.Run("explicit revision", func(t *testing.T) {
		ctl := routepolicy.Controller{Store: memory.NewPolicyStore()}
		r1 := put(ctl, "a")
		put(ctl, "b")
		put(ctl, "c")
		_, restored, err := ctl.Rollback(ctx, r1)
		require.NoError(t, err)
		require.Equal(t, r1, restored)
		p, _ := ctl.Current(ctx)
		require.Equal(t, "a", p.Default)
	})
	t.Run("unknown revision", func(t *testing.T) {
		ctl := routepolicy.Controller{Store: memory.NewPolicyStore()}
		put(ctl, "a")
		_, _, err := ctl.Rollback(ctx, 42)
		require.ErrorContains(t, err, "revision 42 is not in the history")
	})
	t.Run("rollback skips the capability check", func(t *testing.T) {
		store, reg := memory.NewPolicyStore(), memory.NewSessionRegistry()
		ctl := routepolicy.Controller{Store: store, Registry: reg}
		require.NoError(t, reg.Heartbeat(ctx, storage.GatewayInfo{ID: "old", Boot: "b", State: storage.GatewayServing}, time.Hour))
		_, err := ctl.Put(ctx, canaryPolicy(0, nil), routepolicy.PutOptions{Force: true})
		require.NoError(t, err)
		_, err = ctl.Put(ctx, canaryPolicy(0, nil), routepolicy.PutOptions{Force: true})
		require.NoError(t, err)
		_, _, err = ctl.Rollback(ctx, 0)
		require.NoError(t, err)
	})
	t.Run("corrupt target document", func(t *testing.T) {
		store := memory.NewPolicyStore()
		_, _ = store.PutPolicy(ctx, 0, 1, []byte(`{"bogus":1}`))
		_, _ = store.PutPolicy(ctx, 1, 2, []byte(`{}`))
		_, _, err := routepolicy.Controller{Store: store}.Rollback(ctx, 0)
		require.Error(t, err)
	})
}

func TestControllerStatus(t *testing.T) {
	ctx := context.Background()
	store, reg := memory.NewPolicyStore(), memory.NewSessionRegistry()
	ctl := routepolicy.Controller{Store: store, Registry: reg}
	beat := func(id string, labels map[string]string, sessions int) {
		require.NoError(t, reg.Heartbeat(ctx, storage.GatewayInfo{ID: id, Boot: "b", State: storage.GatewayServing, Labels: labels, Sessions: sessions}, time.Hour))
	}
	beat("gw-b", map[string]string{"policy_rev": "2", "version": "v2", "suspended": "canary,other", "caps": "route.v1,attrs.set"}, 7)
	beat("gw-a", map[string]string{"policy_rev": "not-a-number"}, 1)

	_, err := store.PutPolicy(ctx, 0, 2, []byte(`{}`))
	require.NoError(t, err)

	st, err := ctl.Status(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, st.Revision)
	require.Len(t, st.Gateways, 2)
	require.Equal(t, "gw-a", st.Gateways[0].ID, "gateways are sorted by id")
	require.EqualValues(t, 0, st.Gateways[0].PolicyRev, "an unparsable policy_rev reads as 0")
	require.Empty(t, st.Gateways[0].Suspended)
	b := st.Gateways[1]
	require.Equal(t, routepolicy.GatewayStatus{ID: "gw-b", State: b.State, Version: "v2", PolicyRev: 2,
		Suspended: []string{"canary", "other"}, Caps: []string{"route.v1", "attrs.set"}, Sessions: 7}, b)
	require.False(t, st.Converged)
	require.Equal(t, []string{"gw-a (rev 0)"}, st.Lagging())

	// without a registry only the revision is known
	st, err = routepolicy.Controller{Store: store}.Status(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, st.Revision)
	require.Empty(t, st.Gateways)
	require.False(t, st.Converged)

	// no gateways at all counts as converged (nothing lags)
	st, err = routepolicy.Controller{Store: store, Registry: memory.NewSessionRegistry()}.Status(ctx)
	require.NoError(t, err)
	require.True(t, st.Converged)

	boom := errors.New("down")
	_, err = routepolicy.Controller{Store: failingStore{PolicyStore: store, readErr: boom}}.Status(ctx)
	require.ErrorIs(t, err, boom)
	st, err = routepolicy.Controller{Store: store, Registry: failingRegistry{SessionRegistry: reg, err: boom}}.Status(ctx)
	require.ErrorIs(t, err, boom)
	require.EqualValues(t, 2, st.Revision, "the revision is still reported next to the error")
}

func TestWaitConvergedEdges(t *testing.T) {
	ctx := context.Background()
	store, reg := memory.NewPolicyStore(), memory.NewSessionRegistry()

	_, err := routepolicy.Controller{Store: store}.WaitConverged(ctx, 1, time.Second)
	require.ErrorIs(t, err, routepolicy.ErrNotConverged, "no registry: convergence is unknown")

	// every gateway already at a higher revision than asked: converged at once
	require.NoError(t, reg.Heartbeat(ctx, storage.GatewayInfo{ID: "g", Boot: "b", State: storage.GatewayServing,
		Labels: map[string]string{"policy_rev": "9"}}, time.Hour))
	st, err := routepolicy.Controller{Store: store, Registry: reg}.WaitConverged(ctx, 3, time.Second)
	require.NoError(t, err)
	require.True(t, st.Converged)

	// a cancelled context ends the wait with the lagging gateway named
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = routepolicy.Controller{Store: store, Registry: reg}.WaitConverged(cctx, 10, time.Minute)
	require.ErrorIs(t, err, routepolicy.ErrNotConverged)
	require.ErrorContains(t, err, "g (rev 9)")
}

func TestDurationJSON(t *testing.T) {
	tests := []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{`"90s"`, 90 * time.Second, false},
		{`"1h30m"`, 90 * time.Minute, false},
		{`2.5`, 2500 * time.Millisecond, false},
		{`60`, time.Minute, false},
		{`"soon"`, 0, true},
		{`true`, 0, true},
		{`{}`, 0, true},
	}
	for _, tc := range tests {
		var d routepolicy.Duration
		err := json.Unmarshal([]byte(tc.in), &d)
		if tc.wantErr {
			require.Error(t, err, tc.in)
			continue
		}
		require.NoError(t, err, tc.in)
		require.Equal(t, tc.want, time.Duration(d), tc.in)
	}
	b, err := json.Marshal(routepolicy.Duration(90 * time.Second))
	require.NoError(t, err)
	require.JSONEq(t, `"1m30s"`, string(b))
}

func TestParseFormatsAndErrors(t *testing.T) {
	yamlDoc := "revision: 4\ndefault: stable\nrules:\n  - name: canary\n    pool: canary\n    match:\n      percent: 10\n    suspend_for: 30s\n"
	p, err := routepolicy.Parse([]byte(yamlDoc))
	require.NoError(t, err)
	require.EqualValues(t, 4, p.Revision)
	require.Equal(t, 30*time.Second, time.Duration(p.Rules[0].SuspendFor))

	pj, err := routepolicy.Parse([]byte(`{"revision":4,"default":"stable","rules":[{"name":"canary","pool":"canary","match":{"percent":10},"suspend_for":"30s"}]}`))
	require.NoError(t, err)
	require.Equal(t, p, pj, "YAML and JSON forms of one document parse alike")

	_, err = routepolicy.Parse([]byte("rules: [\n"))
	require.ErrorContains(t, err, "routepolicy:")
	_, err = routepolicy.Parse([]byte(`{"unknown_field": 1}`))
	require.Error(t, err, "unknown fields are an error")
	_, err = routepolicy.Parse([]byte("unknown_field: 1\n"))
	require.Error(t, err, "unknown fields are an error in YAML too")

	// Marshal round-trips
	out, err := routepolicy.Marshal(p)
	require.NoError(t, err)
	back, err := routepolicy.Parse(out)
	require.NoError(t, err)
	require.Equal(t, p, back)
}

func TestDescribeAndPools(t *testing.T) {
	p := routepolicy.Policy{Revision: 3, Default: "stable", Rules: []routepolicy.Rule{{Name: "a", Pool: "z"}, {Name: "b", Pool: "canary"}, {Name: "c", Pool: "z"}}}
	require.Equal(t, `revision 3, default "stable", 3 rule(s)`, routepolicy.Describe(p))
	require.Equal(t, []string{"canary", "stable", "z"}, p.Pools())
	require.Equal(t, []string{"default"}, routepolicy.Policy{}.Pools())
}

func TestStoreSourceResubscribesAfterDroppedWatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	src := routepolicy.StoreSource{Store: dropOnceStore{PolicyStore: memory.NewPolicyStore(), cancel: cancel}}
	err := src.Watch(ctx, func(uint64, []byte) error { return nil })
	require.ErrorIs(t, err, context.Canceled, "Watch returns the context error once the watch is cancelled")
}

// dropOnceStore ends WatchPolicy with an error and cancels the context, so the
// source's resubscribe pause is cut short by the cancellation.
type dropOnceStore struct {
	storage.PolicyStore
	cancel context.CancelFunc
}

func (d dropOnceStore) WatchPolicy(context.Context, func(uint64, []byte)) error {
	d.cancel()
	return errors.New("watch dropped")
}
