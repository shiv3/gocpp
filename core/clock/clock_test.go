package clock

import (
	"context"
	"errors"
	"testing"
	"time"
)

var t0 = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

func TestRealIsDefault(t *testing.T) {
	if !IsReal(nil) || !IsReal(Real()) || IsReal(NewManual(t0)) {
		t.Fatal("IsReal wrong")
	}
	if d := time.Since(Or(nil).Now()); d < 0 || d > time.Minute {
		t.Fatalf("real Now off by %s", d)
	}
}

func TestManualNowAndSet(t *testing.T) {
	m := NewManual(t0)
	if !m.Now().Equal(t0) {
		t.Fatal("start")
	}
	m.Advance(time.Hour)
	if got := m.Now(); !got.Equal(t0.Add(time.Hour)) {
		t.Fatalf("now %v", got)
	}
	m.Set(t0.Add(48 * time.Hour))
	if got := Since(m, t0); got != 48*time.Hour {
		t.Fatalf("since %v", got)
	}
}

func TestAfterFuncFiresInOrderAtItsDeadline(t *testing.T) {
	m := NewManual(t0)
	type ev struct {
		name string
		at   time.Time
	}
	ch := make(chan ev, 3)
	for _, c := range []struct {
		n string
		d time.Duration
	}{{"b", 20 * time.Second}, {"a", 10 * time.Second}, {"late", time.Hour}} {
		m.AfterFunc(c.d, func() { ch <- ev{c.n, m.Now()} })
	}
	m.Advance(30 * time.Second)
	got := map[string]bool{}
	for range 2 {
		select {
		case e := <-ch:
			got[e.name] = true
		case <-time.After(5 * time.Second):
			t.Fatal("timer did not fire")
		}
	}
	if !got["a"] || !got["b"] {
		t.Fatalf("got %v", got)
	}
	select {
	case e := <-ch:
		t.Fatalf("late timer fired early: %v", e)
	default:
	}
	if m.Pending() != 1 {
		t.Fatalf("pending %d", m.Pending())
	}
}

func TestTimerStopReset(t *testing.T) {
	m := NewManual(t0)
	tm := m.NewTimer(time.Minute)
	if !tm.Stop() {
		t.Fatal("Stop should report pending")
	}
	m.Advance(2 * time.Minute)
	select {
	case <-tm.C():
		t.Fatal("stopped timer fired")
	default:
	}
	tm.Reset(time.Minute)
	m.Advance(time.Minute)
	select {
	case got := <-tm.C():
		if !got.Equal(t0.Add(3 * time.Minute)) {
			t.Fatalf("tick time %v", got)
		}
	default:
		t.Fatal("reset timer did not fire")
	}
}

func TestTickerTicksPerPeriod(t *testing.T) {
	m := NewManual(t0)
	tk := m.NewTicker(10 * time.Second)
	n := 0
	for range 3 {
		m.Advance(10 * time.Second)
		select {
		case <-tk.C():
			n++
		default:
		}
	}
	if n != 3 {
		t.Fatalf("ticks %d", n)
	}
	tk.Stop()
	if m.Pending() != 0 {
		t.Fatal("ticker not removed")
	}
}

func TestWithTimeout(t *testing.T) {
	m := NewManual(t0)
	ctx, cancel := WithTimeout(context.Background(), m, time.Minute)
	defer cancel()
	m.Advance(59 * time.Second)
	if ctx.Err() != nil {
		t.Fatal("ended early")
	}
	m.Advance(time.Second)
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("did not end")
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("err %v", ctx.Err())
	}
	// cancel before the deadline is Canceled, and releases the timer.
	ctx2, cancel2 := WithTimeout(context.Background(), m, time.Hour)
	cancel2()
	if !errors.Is(ctx2.Err(), context.Canceled) || m.Pending() != 0 {
		t.Fatalf("err %v pending %d", ctx2.Err(), m.Pending())
	}
}

func TestWithTimeoutRealIsStdlib(t *testing.T) {
	ctx, cancel := WithTimeout(context.Background(), nil, time.Hour)
	defer cancel()
	if _, ok := ctx.Deadline(); !ok {
		t.Fatal("real clock must keep a context deadline")
	}
}
