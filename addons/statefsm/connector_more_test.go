package statefsm

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/storage"
)

// transitionTable pins the doc comments on Connector's methods: for every
// (state, event) the destination, or "" when the event must be rejected and
// leave the state unchanged.
var transitionTable = map[State]map[Event]State{
	StateAvailable: {
		EventPlugIn: StatePreparing, EventAuthorize: StatePreparing, EventReserve: StateReserved,
		EventFault: StateFaulted, EventChangeAvailability: StateUnavailable,
	},
	StatePreparing: {
		EventPlugIn: StatePreparing, EventAuthorize: StatePreparing, EventStartTransaction: StateCharging,
		EventUnplug: StateAvailable, EventFault: StateFaulted,
	},
	StateCharging: {
		EventSuspendEV: StateSuspendedEV, EventSuspendEVSE: StateSuspendedEVSE,
		EventStopTransaction: StateFinishing, EventFault: StateFaulted,
	},
	StateSuspendedEV: {
		EventSuspendEVSE: StateSuspendedEVSE, EventResume: StateCharging,
		EventStopTransaction: StateFinishing, EventFault: StateFaulted,
	},
	StateSuspendedEVSE: {
		EventSuspendEV: StateSuspendedEV, EventResume: StateCharging,
		EventStopTransaction: StateFinishing, EventFault: StateFaulted,
	},
	StateFinishing: {EventUnplug: StateAvailable, EventFault: StateFaulted},
	StateReserved: {
		EventPlugIn: StatePreparing, EventAuthorize: StatePreparing, EventCancelReservation: StateAvailable,
		EventFault: StateFaulted,
	},
	StateUnavailable: {EventChangeAvailability: StateAvailable, EventFault: StateFaulted},
	StateFaulted:     {EventClearFault: StateAvailable},
}

func TestFireTransitionTable(t *testing.T) {
	for _, from := range States {
		for _, ev := range Events {
			want, legal := transitionTable[from][ev]
			t.Run(from.String()+"/"+ev.String(), func(t *testing.T) {
				c := New("cp", 1, WithInitialState(from))
				if got := c.Can(ev); got != legal {
					t.Fatalf("Can = %v, want %v", got, legal)
				}
				err := c.Fire(ev)
				if !legal {
					if err == nil {
						t.Fatalf("event accepted, state now %s", c.State())
					}
					assertState(t, c, from)
					return
				}
				if err != nil {
					t.Fatalf("Fire: %v", err)
				}
				assertState(t, c, want)
			})
		}
	}
}

func TestStateAndEventValid(t *testing.T) {
	for _, s := range States {
		if !s.Valid() {
			t.Errorf("%s should be valid", s)
		}
	}
	for _, e := range Events {
		if !e.Valid() {
			t.Errorf("%s should be valid", e)
		}
	}
	if State("Bogus").Valid() || State("").Valid() || Event("Bogus").Valid() || Event("").Valid() {
		t.Fatal("unknown values must not be valid")
	}
	if len(States) != 9 || len(Events) != 13 {
		t.Fatalf("States=%d Events=%d", len(States), len(Events))
	}
}

func TestInitialStateSelection(t *testing.T) {
	tests := []struct {
		name  string
		opts  func() []Option
		wantS State
	}{
		{"default", func() []Option { return nil }, StateAvailable},
		{"explicit", func() []Option { return []Option{WithInitialState(StateFaulted)} }, StateFaulted},
		{"invalid initial falls back to Available", func() []Option { return []Option{WithInitialState("Nope")} }, StateAvailable},
		{"stored state wins over initial", func() []Option {
			s := NewMemoryStateStore()
			_ = s.Save("cp", 1, StateCharging)
			return []Option{WithStateStore(s), WithInitialState(StateFaulted)}
		}, StateCharging},
		{"invalid stored state is ignored", func() []Option {
			s := NewMemoryStateStore()
			_ = s.Save("cp", 1, "Nope")
			return []Option{WithStateStore(s), WithInitialState(StateReserved)}
		}, StateReserved},
		{"nil store and nil clock options keep defaults", func() []Option {
			return []Option{WithStateStore(nil), WithClock(nil)}
		}, StateAvailable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := New("cp", 1, tc.opts()...)
			assertState(t, c, tc.wantS)
			if c.CPID() != "cp" || c.ConnectorID() != 1 {
				t.Fatalf("identity = %s/%d", c.CPID(), c.ConnectorID())
			}
		})
	}
}

func TestMemoryStateStoreIsKeyedByChargePointAndConnector(t *testing.T) {
	s := NewMemoryStateStore()
	if _, ok, err := s.Load("a", 1); ok || err != nil {
		t.Fatalf("empty store Load = %v %v", ok, err)
	}
	_ = s.Save("a", 1, StateCharging)
	_ = s.Save("a", 2, StateReserved)
	_ = s.Save("b", 1, StateFaulted)
	for _, tc := range []struct {
		cp   string
		id   int
		want State
	}{{"a", 1, StateCharging}, {"a", 2, StateReserved}, {"b", 1, StateFaulted}} {
		got, ok, _ := s.Load(tc.cp, tc.id)
		if !ok || got != tc.want {
			t.Errorf("Load(%s,%d) = %s %v", tc.cp, tc.id, got, ok)
		}
	}
}

func TestAvailableTransitionsMatchTable(t *testing.T) {
	for _, from := range States {
		c := New("cp", 1, WithInitialState(from))
		var want []string
		for ev := range transitionTable[from] {
			want = append(want, ev.String())
		}
		got := c.AvailableTransitions()
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: AvailableTransitions = %v, want %v", from, got, want)
		}
	}
}

func TestFireRoutesTransactionEvents(t *testing.T) {
	c := New("cp", 1)
	assertNoError(t, c.Fire(EventPlugIn))
	assertNoError(t, c.FireContext(context.Background(), EventStartTransaction))
	assertState(t, c, StateCharging)
	assertNoError(t, c.FireContext(nil, EventStopTransaction)) //nolint:staticcheck // nil ctx is tolerated by contract
	assertState(t, c, StateFinishing)
	assertNoError(t, c.Fire(EventUnplug))
	if err := c.Fire(Event("Bogus")); err == nil {
		t.Fatal("unknown event must be rejected")
	}
	assertState(t, c, StateAvailable)
}

func TestContextVariantsAndNilContext(t *testing.T) {
	c := New("cp", 1)
	ctx := context.Background()
	steps := []struct {
		fn   func() error
		want State
	}{
		{func() error { return c.ReserveContext(ctx) }, StateReserved},
		{func() error { return c.CancelReservationContext(ctx) }, StateAvailable},
		{func() error { return c.PlugInContext(ctx) }, StatePreparing},
		{func() error { return c.AuthorizeContext(ctx) }, StatePreparing},
		{func() error { return c.StartTransactionContext(nil, TransactionBegin{}) }, StateCharging}, //nolint:staticcheck
		{func() error { return c.SuspendEVContext(ctx) }, StateSuspendedEV},
		{func() error { return c.SuspendEVSEContext(ctx) }, StateSuspendedEVSE},
		{func() error { return c.ResumeContext(ctx) }, StateCharging},
		{func() error { return c.StopTransactionContext(nil, TransactionEnd{}) }, StateFinishing}, //nolint:staticcheck
		{func() error { return c.UnplugContext(ctx) }, StateAvailable},
		{func() error { return c.ChangeAvailabilityContext(ctx) }, StateUnavailable},
		{func() error { return c.FaultContext(ctx) }, StateFaulted},
		{func() error { return c.ClearFaultContext(ctx) }, StateAvailable},
	}
	for i, s := range steps {
		if err := s.fn(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		assertState(t, c, s.want)
	}
}

func TestActiveTransactionIDLifecycle(t *testing.T) {
	c := New("cp", 1)
	if _, ok := c.ActiveTransactionID(); ok {
		t.Fatal("no transaction yet")
	}
	assertNoError(t, c.PlugIn())
	assertNoError(t, c.StartTransaction(TransactionBegin{ID: "tx-1"}))
	if id, ok := c.ActiveTransactionID(); !ok || id != "tx-1" {
		t.Fatalf("active = %q %v", id, ok)
	}
	// Stopping a different transaction ID leaves the recorded one in place.
	assertNoError(t, c.StopTransaction(TransactionEnd{ID: "other"}))
	if id, ok := c.ActiveTransactionID(); !ok || id != "tx-1" {
		t.Fatalf("active after foreign stop = %q %v", id, ok)
	}

	c2 := New("cp", 1)
	assertNoError(t, c2.PlugIn())
	assertNoError(t, c2.StartTransaction(TransactionBegin{ID: "tx-2"}))
	assertNoError(t, c2.StopTransaction(TransactionEnd{ID: "tx-2"}))
	if _, ok := c2.ActiveTransactionID(); ok {
		t.Fatal("transaction must be cleared after its own stop")
	}
}

func TestTransactionStoreFailuresKeepState(t *testing.T) {
	boom := errors.New("boom")
	t.Run("begin fails", func(t *testing.T) {
		c := New("cp", 1, WithTransactionStore(&failingTxStore{beginErr: boom}))
		assertNoError(t, c.PlugIn())
		if err := c.StartTransaction(TransactionBegin{ID: "t"}); !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
		assertState(t, c, StatePreparing)
		if _, ok := c.ActiveTransactionID(); ok {
			t.Fatal("failed start must not record an active transaction")
		}
	})
	t.Run("end fails", func(t *testing.T) {
		c := New("cp", 1, WithTransactionStore(&failingTxStore{endErr: boom}))
		assertNoError(t, c.PlugIn())
		assertNoError(t, c.StartTransaction(TransactionBegin{ID: "t"}))
		if err := c.StopTransaction(TransactionEnd{}); !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
		assertState(t, c, StateCharging)
		if id, ok := c.ActiveTransactionID(); !ok || id != "t" {
			t.Fatalf("active = %q %v", id, ok)
		}
	})
	t.Run("stop without any known id", func(t *testing.T) {
		store := NewMemoryStateStore()
		_ = store.Save("cp", 1, StateCharging) // resumed after restart: no active tx id in memory
		c := New("cp", 1, WithStateStore(store), WithTransactionStore(&failingTxStore{}))
		if err := c.StopTransaction(TransactionEnd{}); !errors.Is(err, ErrTransactionIDRequired) {
			t.Fatalf("err = %v", err)
		}
		assertState(t, c, StateCharging)
	})
	t.Run("stop with explicit id after restart", func(t *testing.T) {
		store := NewMemoryStateStore()
		_ = store.Save("cp", 1, StateCharging)
		ts := &failingTxStore{}
		c := New("cp", 1, WithStateStore(store), WithTransactionStore(ts))
		assertNoError(t, c.StopTransaction(TransactionEnd{ID: "t9", Status: storage.TransactionAborted}))
		assertState(t, c, StateFinishing)
		if ts.endID != "t9" || ts.end.Status != storage.TransactionAborted {
			t.Fatalf("end = %q %+v", ts.endID, ts.end)
		}
	})
}

func TestStopFromIllegalStateDoesNotTouchTransactionStore(t *testing.T) {
	ts := &failingTxStore{}
	c := New("cp", 1, WithTransactionStore(ts))
	if err := c.StopTransaction(TransactionEnd{ID: "t"}); err == nil {
		t.Fatal("stop from Available must fail")
	}
	if err := c.StartTransaction(TransactionBegin{ID: "t"}); err == nil {
		t.Fatal("start from Available must fail")
	}
	if ts.calls != 0 {
		t.Fatalf("transaction store called %d times for rejected events", ts.calls)
	}
}

func TestTransactionTimestampsAndMetadata(t *testing.T) {
	clock := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	start := clock.Add(-time.Hour)
	end := clock.Add(time.Hour)
	ts := &failingTxStore{}
	c := New("cp", 3, WithTransactionStore(ts), WithClock(func() time.Time { return clock }))
	assertNoError(t, c.PlugIn())
	meta := map[string]any{"k": "v"}
	assertNoError(t, c.StartTransaction(TransactionBegin{ID: "t", StartedAt: start, Metadata: meta}))
	meta["k"] = "mutated"
	if !ts.begin.StartedAt.Equal(start) || ts.begin.Metadata["k"] != "v" {
		t.Fatalf("begin = %+v (explicit time kept, metadata copied)", ts.begin)
	}
	assertNoError(t, c.StopTransaction(TransactionEnd{EndedAt: end, MeterStop: 9}))
	if !ts.end.EndedAt.Equal(end) || ts.end.MeterStop != 9 {
		t.Fatalf("end = %+v", ts.end)
	}
	if got := (TransactionBegin{Metadata: map[string]any{}}).transaction(c).Metadata; got != nil {
		t.Fatalf("empty metadata should be nil, got %v", got)
	}
}

func TestStateStoreErrors(t *testing.T) {
	boom := errors.New("store down")
	t.Run("load error blocks every operation", func(t *testing.T) {
		c := New("cp", 1, WithStateStore(&errStateStore{loadErr: boom}))
		for name, err := range map[string]error{
			"PlugIn": c.PlugIn(), "Start": c.StartTransaction(TransactionBegin{}),
			"Stop": c.StopTransaction(TransactionEnd{}), "Fire": c.Fire(EventFault),
		} {
			if !errors.Is(err, boom) {
				t.Errorf("%s err = %v, want wrapped load error", name, err)
			}
		}
		assertState(t, c, StateAvailable)
	})
	t.Run("save error is reported", func(t *testing.T) {
		c := New("cp", 1, WithStateStore(&errStateStore{saveErr: boom}))
		if err := c.PlugIn(); !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestSameStateTransitionStillPersists(t *testing.T) {
	// PlugIn while Preparing is legal and is a no-op transition; the state is still saved.
	st := &errStateStore{}
	c := New("cp", 1, WithStateStore(st))
	assertNoError(t, c.PlugIn())
	st.saves = 0
	assertNoError(t, c.PlugIn())
	if st.saves != 1 {
		t.Fatalf("saves = %d, want 1", st.saves)
	}
}

type failingTxStore struct {
	beginErr, endErr error
	calls            int
	begin            storage.Transaction
	endID            string
	end              storage.TransactionEnd
}

func (s *failingTxStore) Begin(_ context.Context, tx storage.Transaction) error {
	s.calls++
	s.begin = tx
	return s.beginErr
}
func (s *failingTxStore) Update(context.Context, string, storage.TransactionMutation) error {
	return nil
}
func (s *failingTxStore) End(_ context.Context, id string, e storage.TransactionEnd) error {
	s.calls++
	s.endID, s.end = id, e
	return s.endErr
}
func (s *failingTxStore) Get(context.Context, string) (storage.Transaction, error) {
	return storage.Transaction{}, errors.New("not found")
}
func (s *failingTxStore) ListActive(context.Context, string) ([]storage.Transaction, error) {
	return nil, nil
}

type errStateStore struct {
	loadErr, saveErr error
	saves            int
}

func (s *errStateStore) Save(string, int, State) error { s.saves++; return s.saveErr }
func (s *errStateStore) Load(string, int) (State, bool, error) {
	return "", false, s.loadErr
}
