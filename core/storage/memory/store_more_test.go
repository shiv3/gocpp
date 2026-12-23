package memory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/storage"
	"github.com/shiv3/gocpp/core/storage/memory"
	"github.com/stretchr/testify/require"
)

func TestTransactionStoreUpdateGetAndErrors(t *testing.T) {
	ctx := context.Background()
	s := memory.NewTransactionStore()
	start := time.Unix(1000, 0)
	require.NoError(t, s.Begin(ctx, storage.Transaction{ID: "t1", CPID: "CP_1", EVSEID: 2, IDTag: "tag", StartedAt: start, MeterStart: 10, Status: storage.TransactionActive}))
	require.Error(t, s.Begin(ctx, storage.Transaction{ID: "t1", CPID: "CP_1"}), "a transaction id is supplied by the caller and must be unique")

	meter, status := 77, storage.TransactionAborted
	require.NoError(t, s.Update(ctx, "t1", storage.TransactionMutation{MeterValue: &meter}))
	got, err := s.Get(ctx, "t1")
	require.NoError(t, err)
	require.Equal(t, storage.TransactionActive, got.Status, "a mutation without Status leaves it alone")
	require.NotNil(t, got.MeterStop)
	require.Equal(t, 77, *got.MeterStop)
	require.Equal(t, 10, got.MeterStart)
	require.Equal(t, 2, got.EVSEID)

	require.NoError(t, s.Update(ctx, "t1", storage.TransactionMutation{Status: &status}))
	got, err = s.Get(ctx, "t1")
	require.NoError(t, err)
	require.Equal(t, storage.TransactionAborted, got.Status)
	require.Equal(t, 77, *got.MeterStop, "a mutation without MeterValue leaves it alone")

	// an empty mutation is a no-op, not an error
	require.NoError(t, s.Update(ctx, "t1", storage.TransactionMutation{}))

	// unknown ids fail for every operation that needs the record
	require.Error(t, s.Update(ctx, "nope", storage.TransactionMutation{}))
	require.Error(t, s.End(ctx, "nope", storage.TransactionEnd{}))
	_, err = s.Get(ctx, "nope")
	require.Error(t, err)
}

func TestTransactionStoreEndAndListActiveByChargePoint(t *testing.T) {
	ctx := context.Background()
	s := memory.NewTransactionStore()
	for _, tx := range []storage.Transaction{
		{ID: "a", CPID: "CP_1", Status: storage.TransactionActive},
		{ID: "b", CPID: "CP_1", Status: storage.TransactionActive},
		{ID: "c", CPID: "CP_2", Status: storage.TransactionActive},
		{ID: "d", CPID: "CP_1", Status: storage.TransactionCompleted},
	} {
		require.NoError(t, s.Begin(ctx, tx))
	}
	ids := func(cp string) []string {
		txs, err := s.ListActive(ctx, cp)
		require.NoError(t, err)
		var out []string
		for _, tx := range txs {
			out = append(out, tx.ID)
		}
		return out
	}
	require.ElementsMatch(t, []string{"a", "b"}, ids("CP_1"), "completed transactions are not active")
	require.Equal(t, []string{"c"}, ids("CP_2"))
	require.Empty(t, ids("CP_9"))

	end := time.Unix(2000, 0)
	require.NoError(t, s.End(ctx, "a", storage.TransactionEnd{EndedAt: end, MeterStop: 5, Status: storage.TransactionCompleted}))
	got, err := s.Get(ctx, "a")
	require.NoError(t, err)
	require.Equal(t, end, *got.EndedAt)
	require.Equal(t, 5, *got.MeterStop)
	require.Equal(t, storage.TransactionCompleted, got.Status)
	require.Equal(t, []string{"b"}, ids("CP_1"))
}

func TestConfigStoreListDeleteIsolationAndCopy(t *testing.T) {
	ctx := context.Background()
	s := memory.NewConfigStore()
	require.NoError(t, s.Put(ctx, "CP_1", "a", "1"))
	require.NoError(t, s.Put(ctx, "CP_1", "b", "2"))
	require.NoError(t, s.Put(ctx, "CP_2", "a", "9"))
	require.NoError(t, s.Put(ctx, "CP_1", "a", "1b"), "Put replaces")

	m, err := s.List(ctx, "CP_1")
	require.NoError(t, err)
	require.Equal(t, map[string]string{"a": "1b", "b": "2"}, m)
	m["a"] = "mutated"
	m2, _ := s.List(ctx, "CP_1")
	require.Equal(t, "1b", m2["a"], "List returns a copy")

	empty, err := s.List(ctx, "CP_unknown")
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)

	require.NoError(t, s.Delete(ctx, "CP_1", "a"))
	_, ok, _ := s.Get(ctx, "CP_1", "a")
	require.False(t, ok)
	v, ok, _ := s.Get(ctx, "CP_2", "a")
	require.True(t, ok)
	require.Equal(t, "9", v)
	require.NoError(t, s.Delete(ctx, "CP_1", "never-set"), "deleting an absent key is not an error")
	require.NoError(t, s.Delete(ctx, "CP_unknown", "x"))
}

func TestStateStore(t *testing.T) {
	ctx := context.Background()
	s := memory.NewStateStore()
	d, err := s.State(ctx, "k")
	require.NoError(t, err)
	require.Nil(t, d, "no document: nil data and a nil error")

	in := []byte("v1")
	require.NoError(t, s.PutState(ctx, "k", in))
	in[0] = 'X'
	d, _ = s.State(ctx, "k")
	require.Equal(t, []byte("v1"), d, "PutState copies its input")
	d[0] = 'Y'
	d, _ = s.State(ctx, "k")
	require.Equal(t, []byte("v1"), d, "State returns a copy")

	require.NoError(t, s.PutState(ctx, "k", []byte("v2")))
	d, _ = s.State(ctx, "k")
	require.Equal(t, []byte("v2"), d, "an earlier document is replaced")

	require.NoError(t, s.DeleteState(ctx, "k"))
	d, _ = s.State(ctx, "k")
	require.Nil(t, d)
	require.NoError(t, s.DeleteState(ctx, "k"), "no error when absent")
}

func TestPolicyStoreCompareAndSetAndHistory(t *testing.T) {
	ctx := context.Background()
	s := memory.NewPolicyStore()
	rev, data, err := s.Policy(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 0, rev)
	require.Empty(t, data)

	_, err = s.PutPolicy(ctx, 3, 3, []byte("x"))
	require.ErrorIs(t, err, storage.ErrPolicyRevision, "rev must be greater than prevRev")
	_, err = s.PutPolicy(ctx, 3, 2, []byte("x"))
	require.ErrorIs(t, err, storage.ErrPolicyRevision)

	ok, err := s.PutPolicy(ctx, 5, 6, []byte("x"))
	require.NoError(t, err)
	require.False(t, ok, "prevRev must equal the stored revision (0 when none)")

	buf := []byte("one")
	ok, err = s.PutPolicy(ctx, 0, 1, buf)
	require.NoError(t, err)
	require.True(t, ok)
	buf[0] = 'X'
	_, data, _ = s.Policy(ctx)
	require.Equal(t, []byte("one"), data, "PutPolicy copies its input")
	data[0] = 'Y'
	_, data, _ = s.Policy(ctx)
	require.Equal(t, []byte("one"), data, "Policy returns a copy")

	ok, _ = s.PutPolicy(ctx, 0, 2, []byte("stale"))
	require.False(t, ok, "a second writer with the old prevRev loses")
	ok, _ = s.PutPolicy(ctx, 1, 4, []byte("four"))
	require.True(t, ok, "revisions need only be increasing, not consecutive")

	hist, err := s.PolicyHistory(ctx)
	require.NoError(t, err)
	require.Len(t, hist, 2)
	require.EqualValues(t, 4, hist[0].Rev, "history is newest first")
	require.EqualValues(t, 1, hist[1].Rev)
	require.False(t, hist[0].At.IsZero())
}

func TestPolicyStoreHistoryIsBounded(t *testing.T) {
	ctx := context.Background()
	s := memory.NewPolicyStore()
	n := storage.PolicyHistoryLimit + 5
	for i := 1; i <= n; i++ {
		ok, err := s.PutPolicy(ctx, uint64(i-1), uint64(i), []byte{byte(i)})
		require.NoError(t, err)
		require.True(t, ok)
	}
	hist, _ := s.PolicyHistory(ctx)
	require.Len(t, hist, storage.PolicyHistoryLimit)
	require.EqualValues(t, n, hist[0].Rev)
	require.EqualValues(t, n-storage.PolicyHistoryLimit+1, hist[len(hist)-1].Rev, "the oldest revisions fall off")
}

func TestPolicyStoreWatchDeliversCurrentThenEveryNewRevision(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := memory.NewPolicyStore()
	ok, _ := s.PutPolicy(ctx, 0, 1, []byte("one"))
	require.True(t, ok)

	type ev struct {
		rev  uint64
		data string
	}
	events := make(chan ev, 8)
	done := make(chan error, 1)
	go func() {
		done <- s.WatchPolicy(ctx, func(r uint64, d []byte) { events <- ev{r, string(d)} })
	}()
	require.Equal(t, ev{1, "one"}, <-events, "the current policy is delivered first")

	ok, _ = s.PutPolicy(ctx, 1, 2, []byte("two"))
	require.True(t, ok)
	require.Equal(t, ev{2, "two"}, <-events)
	ok, _ = s.PutPolicy(ctx, 2, 3, []byte("three"))
	require.True(t, ok)
	require.Equal(t, ev{3, "three"}, <-events)

	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	select {
	case e := <-events:
		t.Fatalf("event after cancel: %+v", e)
	default:
	}
}

func TestPolicyStoreWatchWithNothingStoredWaitsForFirstPolicy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := memory.NewPolicyStore()
	events := make(chan uint64, 2)
	done := make(chan error, 1)
	go func() { done <- s.WatchPolicy(ctx, func(r uint64, _ []byte) { events <- r }) }()
	select {
	case r := <-events:
		t.Fatalf("callback with nothing stored: rev %d", r)
	default:
	}
	// The watcher may not be registered yet; a put before it registers is still
	// seen because the watcher reads the current policy after registering.
	ok, _ := s.PutPolicy(ctx, 0, 7, []byte("x"))
	require.True(t, ok)
	require.EqualValues(t, 7, <-events)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
}

func TestSingleInstanceRouterContract(t *testing.T) {
	r := memory.NewRouter()
	_, err := r.CallLocal(context.Background(), "CP", "Reset", nil)
	require.ErrorIs(t, err, storage.ErrNotLocal)
	_, err = r.CallRemote(context.Background(), "CP", "Reset", nil)
	require.ErrorIs(t, err, storage.ErrRouterNotImplemented)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.ServeRemote(ctx, nil) }()
	select {
	case err := <-done:
		t.Fatalf("ServeRemote returned before ctx ended: %v", err)
	default:
	}
	cancel()
	require.ErrorIs(t, <-done, context.Canceled, "ServeRemote blocks until ctx is cancelled")
}

func TestInProcessHubRoutesToTheBoundInstance(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	hub := memory.NewInProcessHub()
	a, b := hub.Router("inst-a"), hub.Router("inst-b")

	hub.Bind("CP_1", "inst-b")
	var gotCP, gotAction string
	var gotReq []byte
	served := make(chan error, 1)
	go func() {
		served <- b.ServeRemote(ctx, func(_ context.Context, cp, action string, req []byte) ([]byte, error) {
			gotCP, gotAction, gotReq = cp, action, req
			return []byte(`{"ok":true}`), nil
		})
	}()

	// The handler registers asynchronously: wait until the hub routes to it.
	var resp []byte
	require.Eventually(t, func() bool {
		var err error
		resp, err = a.CallRemote(ctx, "CP_1", "Reset", []byte(`{"t":1}`))
		return err == nil
	}, 5*time.Second, time.Millisecond)
	require.JSONEq(t, `{"ok":true}`, string(resp))
	require.Equal(t, "CP_1", gotCP)
	require.Equal(t, "Reset", gotAction)
	require.JSONEq(t, `{"t":1}`, string(gotReq))

	_, err := a.CallRemote(ctx, "CP_unbound", "Reset", nil)
	require.ErrorIs(t, err, storage.ErrNotLocal, "a charge point nobody holds")
	hub.Bind("CP_2", "inst-c")
	_, err = a.CallRemote(ctx, "CP_2", "Reset", nil)
	require.ErrorIs(t, err, storage.ErrNotLocal, "an instance that serves nothing")
	_, err = a.CallLocal(ctx, "CP_1", "Reset", nil)
	require.ErrorIs(t, err, storage.ErrNotLocal)

	// Registries of different instances share the hub's global route table
	// but not their local connection tables.
	ra, rb := hub.Registry(), hub.Registry()
	inst, found, err := ra.LookupGlobal(ctx, "CP_1")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "inst-b", inst)
	require.NoError(t, ra.PutLocal(ctx, "CP_L", fakeConn{"CP_L"}))
	_, found = rb.GetLocal("CP_L")
	require.False(t, found)
	n := 0
	ra.RangeLocal(func(string, storage.LiveConn) bool { n++; return true })
	require.Equal(t, 1, n)
	require.NoError(t, rb.DeleteGlobal(ctx, "CP_1"))
	_, found, _ = ra.LookupGlobal(ctx, "CP_1")
	require.False(t, found, "DeleteGlobal through one registry removes the shared route")

	// Cancelling ServeRemote unregisters the handler.
	hub.Bind("CP_1", "inst-b")
	cancel()
	require.ErrorIs(t, <-served, context.Canceled)
	_, err = a.CallRemote(context.Background(), "CP_1", "Reset", nil)
	require.ErrorIs(t, err, storage.ErrNotLocal)
}

func TestInProcessHubPropagatesHandlerError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := memory.NewInProcessHub()
	hub.Bind("CP_1", "inst-b")
	boom := errors.New("handler failed")
	go func() {
		_ = hub.Router("inst-b").ServeRemote(ctx, func(context.Context, string, string, []byte) ([]byte, error) { return nil, boom })
	}()
	require.Eventually(t, func() bool {
		_, err := hub.Router("inst-a").CallRemote(ctx, "CP_1", "X", nil)
		return errors.Is(err, boom)
	}, 5*time.Second, time.Millisecond)
}

func TestRegistryDeleteGlobalIfOnlyRemovesOwnRoute(t *testing.T) {
	ctx := context.Background()
	r := memory.NewConnectionRegistry()
	d, ok := r.(storage.OwnedGlobalDeleter)
	require.True(t, ok)
	require.NoError(t, r.PutGlobal(ctx, "CP_1", "inst-a"))
	deleted, err := d.DeleteGlobalIf(ctx, "CP_1", "inst-b")
	require.NoError(t, err)
	require.False(t, deleted, "a route owned by another instance is kept")
	deleted, _ = d.DeleteGlobalIf(ctx, "CP_missing", "inst-a")
	require.False(t, deleted)
	deleted, _ = d.DeleteGlobalIf(ctx, "CP_1", "inst-a")
	require.True(t, deleted)
	require.NoError(t, r.DeleteGlobal(ctx, "CP_1"), "deleting an absent route is not an error")
}
