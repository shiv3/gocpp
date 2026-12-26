package dispatcher

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/observability"
	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/core/transport"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

// echoPeer answers every CALL it is sent with a CALLRESULT at once.
func echoPeer(f *transport.FakeWS, stop <-chan struct{}) {
	for {
		select {
		case raw := <-f.Sent():
			var arr []json.RawMessage
			if json.Unmarshal(raw, &arr) == nil && len(arr) >= 2 {
				f.Inject([]byte(`[3,` + string(arr[1]) + `,{}]`))
			}
		case <-stop:
			return
		}
	}
}

// An observer must see a CALL before the CALLRESULT that answers it, even when
// the peer answers at once and the observer is slower than the answer.
func TestFrameObserver_CallBeforeResult(t *testing.T) {
	defer goleak.VerifyNone(t)
	for _, slow := range []time.Duration{0, 300 * time.Microsecond} {
		rec := &frameRec{}
		f := transport.NewFakeWS("ocpp1.6")
		cfg := DefaultConfig()
		cfg.FrameObserver = func(ctx context.Context, ev observability.FrameEvent) {
			if ev.Direction == observability.FrameOut && slow > 0 {
				time.Sleep(slow) // the answer is already on its way
			}
			rec.observe(ctx, ev)
		}
		c := NewConn("CP_1", f, cfg, NewHandlerRegistry())
		c.Start(context.Background())
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() { defer close(done); echoPeer(f, stop) }()

		const n = 300
		for range n {
			_, err := DoCall(context.Background(), c, "Heartbeat", []byte(`{}`))
			require.NoError(t, err)
		}
		close(stop)
		<-done
		require.NoError(t, c.Close(nil))

		evs := rec.snapshot()
		require.Len(t, evs, 2*n)
		seenCall := map[string]bool{}
		for i, ev := range evs {
			switch ev.Type {
			case ocppj.Call:
				require.Equal(t, observability.FrameOut, ev.Direction)
				seenCall[ev.MsgID] = true
			case ocppj.CallResult:
				require.True(t, seenCall[ev.MsgID], "event %d: result %s observed before its call (slow=%v)", i, ev.MsgID, slow)
			}
		}
	}
}

// failingWS fails every write.
type failingWS struct{ *transport.FakeWS }

var errBoom = errors.New("boom")

func (failingWS) Write(context.Context, []byte) error { return errBoom }

// A CALL whose write fails is reported before the write, then once more with the
// write error; no result can follow it.
func TestFrameObserver_FailedWriteReportedTwiceSecondWithError(t *testing.T) {
	defer goleak.VerifyNone(t)
	rec := &frameRec{}
	f := failingWS{transport.NewFakeWS("ocpp1.6")}
	cfg := DefaultConfig()
	cfg.FrameObserver = rec.observe
	c := NewConn("CP_1", f, cfg, NewHandlerRegistry())
	c.Start(context.Background())
	defer func() { _ = c.Close(nil) }()

	_, err := DoCall(context.Background(), c, "Heartbeat", []byte(`{}`))
	require.ErrorIs(t, err, errBoom)
	evs := rec.snapshot()
	require.Len(t, evs, 2)
	for _, ev := range evs {
		require.Equal(t, observability.FrameOut, ev.Direction)
		require.Equal(t, ocppj.Call, ev.Type)
	}
	require.NoError(t, evs[0].Err)
	require.ErrorIs(t, evs[1].Err, errBoom)
	require.Equal(t, evs[0].MsgID, evs[1].MsgID)
}

// A peer that sends its next CALL the moment it has a CALLRESULT must not be
// observed before that CALLRESULT.
func TestFrameObserver_ResultBeforeNextCall(t *testing.T) {
	defer goleak.VerifyNone(t)
	rec := &frameRec{}
	f := transport.NewFakeWS("ocpp1.6")
	reg := NewHandlerRegistry()
	reg.Register("Heartbeat", func(context.Context, *Conn, []byte) ([]byte, error) { return []byte(`{}`), nil })
	cfg := DefaultConfig()
	cfg.FrameObserver = func(ctx context.Context, ev observability.FrameEvent) {
		if ev.Direction == observability.FrameOut {
			time.Sleep(300 * time.Microsecond)
		}
		rec.observe(ctx, ev)
	}
	c := NewConn("CP_1", f, cfg, reg)
	c.Start(context.Background())
	defer func() { _ = c.Close(nil) }()

	const n = 200
	for i := range n {
		id := "m" + string(rune('A'+i%26)) + string(rune('a'+i/26))
		f.Inject([]byte(`[2,"` + id + `","Heartbeat",{}]`))
		<-f.Sent() // the peer has the result: it sends the next CALL at once
	}
	evs := rec.waitN(t, 2*n)
	for i := 0; i < len(evs); i += 2 {
		require.Equal(t, observability.FrameIn, evs[i].Direction, "event %d", i)
		require.Equal(t, observability.FrameOut, evs[i+1].Direction, "event %d", i+1)
		require.Equal(t, evs[i].MsgID, evs[i+1].MsgID)
	}
}
