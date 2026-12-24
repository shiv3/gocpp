package txn

import (
	"testing"
	"time"
)

func TestStart16ReplacesActiveOnSameConnector(t *testing.T) {
	s := New()
	a := s.Start16("CP1", 1, "A", 0, time.Time{})
	b := s.Start16("CP1", 1, "B", 10, time.Time{})
	c := s.Start16("CP2", 1, "C", 0, time.Time{})
	if a.ID != "1" || b.ID != "2" || c.ID != "3" {
		t.Fatalf("ids %s %s %s", a.ID, b.ID, c.ID)
	}
	old, _ := s.Get("CP1", "1")
	if old.Active || old.StoppedReason != "Replaced" {
		t.Fatalf("replaced = %+v", old)
	}
	if got := s.List(Filter{CPID: "CP1", ActiveOnly: true}); len(got) != 1 || got[0].ID != "2" {
		t.Fatalf("active CP1 = %+v", got)
	}
	if _, ok := s.Stop16("CP1", 1, 5, time.Time{}, ""); ok {
		t.Fatal("stopping an ended transaction succeeded")
	}
	if ended := s.EndAll("CP2", "Reboot"); len(ended) != 1 || ended[0].StoppedReason != "Reboot" {
		t.Fatalf("EndAll = %+v", ended)
	}
	if got := s.List(Filter{}); len(got) != 3 || got[0].Seq != 1 || got[2].Seq != 3 {
		t.Fatalf("List = %+v", got)
	}
}

func TestEndedListIsBounded(t *testing.T) {
	s := New()
	for range MaxEnded + 5 {
		tx := s.Start16("CP1", 1, "A", 0, time.Time{})
		var id int64
		for _, ch := range tx.ID {
			id = id*10 + int64(ch-'0')
		}
		s.Stop16("CP1", id, 1, time.Time{}, "")
	}
	if got := s.List(Filter{}); len(got) != MaxEnded || got[0].ID != "6" {
		t.Fatalf("kept %d, first %s", len(got), got[0].ID)
	}
}

func TestActiveIsBounded(t *testing.T) {
	s := NewBounded(3)
	clock := time.Unix(0, 0)
	s.now = func() time.Time { clock = clock.Add(time.Second); return clock }
	// A charge point that keeps opening 2.x transactions and never ends them.
	for _, id := range []string{"a", "b", "c"} {
		s.Apply("CP1", Event{Version: "2.0.1", EventType: "Started", TransactionID: id})
	}
	// "a" is updated again, so "b" is now the least recently updated.
	s.Apply("CP1", Event{Version: "2.0.1", EventType: "Updated", TransactionID: "a"})
	s.Apply("CP1", Event{Version: "2.0.1", EventType: "Updated", TransactionID: "d"})
	s.Start16("CP2", 1, "X", 0, time.Time{})

	active := s.List(Filter{ActiveOnly: true})
	if len(active) != 3 {
		t.Fatalf("%d active, want 3: %+v", len(active), active)
	}
	got := map[string]bool{}
	for _, tx := range active {
		got[tx.ID] = true
	}
	if !got["a"] || !got["d"] || !got["1"] {
		t.Fatalf("active = %+v", active)
	}
	for _, id := range []string{"b", "c"} {
		tx, ok := s.Get("CP1", id)
		if !ok || tx.Active || tx.StoppedReason != EvictedReason {
			t.Fatalf("%s = %+v %v, want ended %q", id, tx, ok, EvictedReason)
		}
	}
	// The 1.6 connector index follows evictions: a new start on the same
	// connector replaces exactly the active one.
	s.Start16("CP2", 1, "Y", 0, time.Time{})
	if old, _ := s.Get("CP2", "1"); old.Active || old.StoppedReason != "Replaced" {
		t.Fatalf("replaced = %+v", old)
	}
}

// Start16 must not scan every active transaction: its cost with many active
// transactions of another charge point stays close to its cost without them.
func TestStart16ScalesWithActiveTransactions(t *testing.T) {
	run := func(others int) time.Duration {
		s := NewBounded(0) // unlimited
		for i := range others {
			s.Apply("CPX", Event{Version: "2.0.1", EventType: "Started", TransactionID: formatID(int64(i))})
		}
		start := time.Now()
		for i := range 5000 {
			s.Start16("CP16", i%4+1, "T", 0, time.Time{})
		}
		return time.Since(start)
	}
	base, loaded := run(0), run(20000)
	if loaded > 20*base+50*time.Millisecond {
		t.Fatalf("5000 Start16: %v with 20000 other active transactions, %v without (scan of every active transaction?)", loaded, base)
	}
}

// A charge point retries a TransactionEvent whose answer it did not get
// (2.0.1 Part 2 E13), and an offline queue may deliver an Updated after the
// Ended. Neither creates the ended transaction again.
func TestEventsAfterEndedDoNotRecreate(t *testing.T) {
	s := New()
	s.Apply("CP1", Event{Version: "2.0.1", EventType: "Started", TransactionID: "t1"})
	first := s.Apply("CP1", Event{Version: "2.0.1", EventType: "Ended", TransactionID: "t1", StoppedReason: "Local"})
	again := s.Apply("CP1", Event{Version: "2.0.1", EventType: "Ended", TransactionID: "t1", StoppedReason: "Local"})
	late := s.Apply("CP1", Event{Version: "2.0.1", EventType: "Updated", TransactionID: "t1"})
	if again.Seq != first.Seq || late.Seq != first.Seq || late.Active {
		t.Fatalf("first %+v, again %+v, late %+v", first, again, late)
	}
	if got := s.List(Filter{}); len(got) != 1 || got[0].Active {
		t.Fatalf("List = %+v", got)
	}
	// An evicted transaction comes back with its next event.
	b := NewBounded(1)
	b.Apply("CP1", Event{Version: "2.0.1", EventType: "Started", TransactionID: "x"})
	b.Apply("CP1", Event{Version: "2.0.1", EventType: "Started", TransactionID: "y"})
	if tx := b.Apply("CP1", Event{Version: "2.0.1", EventType: "Updated", TransactionID: "x"}); !tx.Active {
		t.Fatalf("evicted x not recreated: %+v", tx)
	}
	// The same id on another charge point is another transaction.
	if tx := s.Apply("CP2", Event{Version: "2.0.1", EventType: "Updated", TransactionID: "t1"}); !tx.Active || tx.CPID != "CP2" {
		t.Fatalf("CP2 = %+v", tx)
	}
}
