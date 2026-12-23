//go:build go1.25

package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/core/transport"
)

// Model-based test of the pending-call table and the outbound call slot:
// random interleavings of synchronous and asynchronous outbound CALLs (in the
// default serialized mode or in concurrent calls mode), CALLRESULT, CALLERROR,
// answers for unknown, queued or finished calls, caller cancellation, call
// timeouts and connection close, checked against a model of which outcome each
// call must see. Every call ends exactly once with the expected outcome, the
// table holds exactly the calls on the wire, and no goroutine is left blocked
// (synctest reports a deadlock otherwise).

type modelOutcome int

const (
	outPending modelOutcome = iota
	outResult
	outCallError
	outTimeout
	outCanceled
	outClosed
)

func (o modelOutcome) String() string {
	return [...]string{"pending", "result", "callerror", "timeout", "canceled", "closed"}[o]
}

func classifyCallErr(payload []byte, err error) modelOutcome {
	var ce *ocppj.CallError
	switch {
	case err == nil && string(payload) != "":
		return outResult
	case errors.As(err, &ce):
		return outCallError
	case errors.Is(err, ocppj.ErrCallTimeout):
		return outTimeout
	case errors.Is(err, context.Canceled):
		return outCanceled
	case err != nil:
		return outClosed
	}
	return outPending
}

const modelCallTimeout = 10 * time.Second

// runPendingModel interprets ops and fails t on the first divergence.
func runPendingModel(t *testing.T, ops []byte) {
	synctest.Test(t, func(t *testing.T) {
		f := transport.NewFakeWS("ocpp1.6")
		cfg := DefaultConfig()
		cfg.CallTimeout = modelCallTimeout
		// No keepalive and no read deadline: the model lets minutes of fake
		// time pass without inbound traffic, which would otherwise close the
		// connection.
		cfg.PingInterval, cfg.ReadTimeout = 0, 0
		serialized := len(ops) > 0 && ops[0]&1 == 1
		cfg.SerializeOutboundCalls = serialized
		c := NewConn("CP_MODEL", f, cfg, NewHandlerRegistry())
		c.Start(context.Background())

		stopDrain := make(chan struct{})
		drained := make(chan struct{})
		go func() {
			defer close(drained)
			for {
				select {
				case <-f.Sent():
				case <-stopDrain:
					return
				}
			}
		}()

		type call struct {
			id      string
			start   time.Time // when it got on the wire (zero while queued)
			sent    bool
			async   bool
			cancel  context.CancelFunc
			want    modelOutcome
			got     chan modelOutcome
			settled bool
		}
		var calls []*call
		closed := false
		live := func() []*call {
			var l []*call
			for _, cl := range calls {
				if cl.want == outPending {
					l = append(l, cl)
				}
			}
			return l
		}
		onWire := func() []*call {
			var l []*call
			for _, cl := range live() {
				if cl.sent {
					l = append(l, cl)
				}
			}
			return l
		}
		// promote puts calls on the wire: every live call in concurrent mode,
		// the oldest live call (FIFO slot) in serialized mode, at time at.
		promote := func(at time.Time) {
			for _, cl := range live() {
				if cl.sent {
					if serialized {
						return
					}
					continue
				}
				cl.sent, cl.start = true, at
				if serialized {
					return
				}
			}
		}
		pick := func(i int, arg byte) *call {
			l := live()
			if len(l) == 0 {
				return nil
			}
			return l[int(arg)%len(l)]
		}
		check := func(step int) {
			synctest.Wait()
			// Serialized async callbacks fire in submission order: one whose
			// call has ended still waits for every earlier async callback.
			asyncWaiting := false
			for _, cl := range calls {
				if serialized && cl.async && asyncWaiting {
					select {
					case o := <-cl.got:
						t.Fatalf("step %d (ops %v): async call %s delivered %v before an earlier callback", step, ops, cl.id, o)
					default:
					}
					continue
				}
				if cl.async && cl.want == outPending {
					asyncWaiting = true
				}
				select {
				case o := <-cl.got:
					if cl.settled {
						t.Fatalf("step %d: call %s ended twice (%v)", step, cl.id, o)
					}
					if o != cl.want {
						t.Fatalf("step %d (ops %v): call %s ended %v, model says %v", step, ops, cl.id, o, cl.want)
					}
					cl.settled = true
				default:
					if cl.want != outPending && !cl.settled {
						t.Fatalf("step %d (ops %v): call %s did not end, model says %v", step, ops, cl.id, cl.want)
					}
				}
			}
			if !closed {
				if n, want := c.pending.len(), len(onWire()); n != want {
					t.Fatalf("step %d (ops %v): pending table holds %d, model %d", step, ops, n, want)
				}
			}
		}
		// Timeouts the model expects once the fake clock reaches now. In
		// serialized mode the next call's timeout starts when the previous one
		// ends, so several can expire in one step.
		expire := func() {
			now := time.Now()
			for {
				var first *call
				for _, cl := range onWire() {
					if first == nil || cl.start.Before(first.start) {
						first = cl
					}
				}
				if first == nil || now.Before(first.start.Add(modelCallTimeout)) {
					return
				}
				first.want = outTimeout
				promote(first.start.Add(modelCallTimeout))
			}
		}

		for i := 0; i+1 < len(ops); i += 2 {
			op, arg := ops[i]%8, ops[i+1]
			switch op {
			case 0, 1: // start a call: op 0 synchronous, op 1 asynchronous
				if closed || len(live()) >= 32 {
					continue
				}
				ctx, cancel := context.WithCancel(context.Background())
				cl := &call{id: fmt.Sprintf("m%d", len(calls)), async: op == 1, cancel: cancel, got: make(chan modelOutcome, 2)}
				calls = append(calls, cl)
				cctx := ocppj.ContextWithOutboundMessageID(ctx, cl.id)
				if op == 0 {
					go func() {
						p, err := DoCall(cctx, c, "Heartbeat", []byte(`{}`))
						cl.got <- classifyCallErr(p, err)
					}()
				} else if err := DoCallAsync(cctx, c, "Heartbeat", []byte(`{}`), func(p []byte, err error) {
					cl.got <- classifyCallErr(p, err)
				}); err != nil {
					t.Fatalf("step %d: DoCallAsync: %v", i/2, err)
				}
				promote(time.Now())
			case 2, 3: // CALLRESULT or CALLERROR; for a queued call it is an unknown id
				if cl := pick(i, arg); cl != nil && !closed {
					if op == 2 {
						f.Inject([]byte(`[3,"` + cl.id + `",{"currentTime":"2026-01-01T00:00:00Z"}]`))
					} else {
						f.Inject([]byte(`[4,"` + cl.id + `","GenericError","x",{}]`))
					}
					if cl.sent {
						cl.want = outResult
						if op == 3 {
							cl.want = outCallError
						}
						promote(time.Now())
					}
				}
			case 4: // answer for a finished or unknown call: ignored
				if closed {
					continue
				}
				id := fmt.Sprintf("unknown-%d", arg)
				if len(calls) > 0 {
					if cl := calls[int(arg)%len(calls)]; cl.want != outPending {
						id = cl.id
					}
				}
				if arg%2 == 0 {
					f.Inject([]byte(`[3,"` + id + `",{"currentTime":"2026-01-01T00:00:00Z"}]`))
				} else {
					f.Inject([]byte(`[4,"` + id + `","GenericError","x",{}]`))
				}
			case 5: // the caller gives up
				// In serialized mode only a queued call is cancelled: what a
				// cancelled call on the wire does to the slot (release it at
				// once, or keep it until the answer or the timeout as OCPP-J
				// 4.1.1 asks) is not what this model pins.
				if cl := pick(i, arg); cl != nil && !(serialized && cl.sent) {
					cl.cancel()
					cl.want = outCanceled
					promote(time.Now())
				}
			case 6: // time passes; 3s steps never land on a 10s deadline exactly
				time.Sleep(time.Duration(1+int(arg)%4) * 3 * time.Second)
				expire()
			case 7: // close the connection (rarely)
				if arg%4 != 0 || closed {
					continue
				}
				_ = c.Close(nil)
				closed = true
				for _, cl := range live() {
					cl.want = outClosed
				}
			}
			check(i / 2)
		}
		// Let every remaining call run out (one timeout each when serialized).
		for n := 0; len(live()) > 0; n++ {
			if n > len(calls) {
				t.Fatalf("ops %v: calls still waiting after every timeout", ops)
			}
			time.Sleep(modelCallTimeout + time.Second)
			expire()
			check(len(ops))
		}
		if n := c.pending.len(); n != 0 {
			t.Fatalf("ops %v: %d entries left in the pending table", ops, n)
		}
		for _, cl := range calls {
			cl.cancel()
		}
		_ = c.Close(nil)
		close(stopDrain)
		<-drained
	})
}

func TestPendingModelRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	n := 300
	if testing.Short() {
		n = 50
	}
	for range n {
		ops := make([]byte, 2*(5+r.IntN(40)))
		for i := range ops {
			ops[i] = byte(r.UintN(256))
		}
		runPendingModel(t, ops)
		if t.Failed() {
			return
		}
	}
}

func FuzzPendingModel(f *testing.F) {
	f.Add([]byte{0, 0, 2, 0})
	f.Add([]byte{0, 0, 0, 0, 3, 1, 6, 3, 2, 0})
	f.Add([]byte{0, 0, 5, 0, 4, 0, 0, 0, 7, 0})
	f.Add([]byte{0, 0, 6, 3, 4, 1, 2, 0})
	f.Add([]byte{1, 0, 0, 0, 1, 0, 2, 1, 2, 0, 6, 3, 5, 0, 3, 0})
	f.Add([]byte{1, 0, 1, 0, 1, 0, 6, 3, 6, 3, 6, 3, 7, 0})
	f.Fuzz(func(t *testing.T, ops []byte) {
		if len(ops) > 200 {
			ops = ops[:200]
		}
		runPendingModel(t, ops)
	})
}
