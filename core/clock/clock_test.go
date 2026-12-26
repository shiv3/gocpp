package clock

import (
	"context"
	"errors"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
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

// A context derived from a clock timeout context must see the timeout as
// DeadlineExceeded, as it does with the standard library.
func TestWithTimeoutDerivedContextsSeeDeadlineExceeded(t *testing.T) {
	defer goleak.VerifyNone(t)
	m := NewManual(t0)
	parent, cancel := WithTimeout(context.Background(), m, time.Minute)
	defer cancel()
	type key struct{}
	c1, cancel1 := context.WithCancel(context.WithValue(parent, key{}, "v"))
	defer cancel1()
	c2, cancel2 := context.WithTimeout(c1, time.Hour) // a real timeout further out
	defer cancel2()
	c3, cancel3 := WithTimeout(c2, m, time.Hour) // and a clock one
	defer cancel3()

	m.Advance(time.Minute)
	for name, c := range map[string]context.Context{"parent": parent, "one level": c1, "two levels": c2, "clock child": c3} {
		select {
		case <-c.Done():
		case <-time.After(5 * time.Second):
			t.Fatalf("%s not done", name)
		}
		require.ErrorIs(t, c.Err(), context.DeadlineExceeded, name)
	}
	require.Equal(t, "v", c3.Value(key{}))
}

// Parent cancellation and a parent's own deadline are reported as themselves.
func TestWithTimeoutParentEndsReportedAsThemselves(t *testing.T) {
	defer goleak.VerifyNone(t)
	m := NewManual(t0)

	pc, cancelP := context.WithCancel(context.Background())
	c, cancel := WithTimeout(pc, m, time.Hour)
	defer cancel()
	d, cancelD := context.WithCancel(c)
	defer cancelD()
	cancelP()
	<-c.Done()
	<-d.Done()
	require.ErrorIs(t, c.Err(), context.Canceled)
	require.ErrorIs(t, d.Err(), context.Canceled)
	require.Zero(t, m.Pending(), "timer released when the parent ended")

	pd, cancelPD := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelPD()
	c2, cancel2 := WithTimeout(pd, m, time.Hour)
	defer cancel2()
	<-c2.Done()
	require.ErrorIs(t, c2.Err(), context.DeadlineExceeded)
	dl, ok := c2.Deadline()
	require.True(t, ok, "the parent's deadline stays visible")
	require.False(t, dl.IsZero())
}

// Cancelling a derived context does not end its parent, and cancel is idempotent.
func TestWithTimeoutChildCancelIsLocal(t *testing.T) {
	defer goleak.VerifyNone(t)
	m := NewManual(t0)
	p, cancel := WithTimeout(context.Background(), m, time.Hour)
	c, cancelC := context.WithCancel(p)
	cancelC()
	require.ErrorIs(t, c.Err(), context.Canceled)
	require.NoError(t, p.Err())
	cancel()
	cancel()
	require.ErrorIs(t, p.Err(), context.Canceled)
}
