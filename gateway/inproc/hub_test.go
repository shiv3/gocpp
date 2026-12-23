package inproc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/shiv3/gocpp/gateway"
	"github.com/shiv3/gocpp/gateway/inproc"
)

// The backend end of the in-process link reaching gateways (package doc:
// "every gateway [is reachable] from every backend"), and the Sent contract
// of gateway.Sent: NotSent means "nothing was written to the charger;
// retrying is safe".

type fakeGateway struct {
	name     string
	calls    []gateway.CallRequest
	sends    int
	controls int
	located  map[string]gateway.Located
}

func (f *fakeGateway) Call(_ context.Context, req gateway.CallRequest) (gateway.CallReply, error) {
	f.calls = append(f.calls, req)
	return gateway.CallReply{Sent: gateway.Answered, Payload: []byte(`"` + f.name + `"`)}, nil
}

func (f *fakeGateway) Send(context.Context, gateway.CallRequest) error {
	f.sends++
	return nil
}

func (f *fakeGateway) Control(context.Context, gateway.ControlRequest) error {
	f.controls++
	return nil
}

type locatingGateway struct {
	fakeGateway
}

func (l *locatingGateway) LocateSession(cpID string) (gateway.Located, bool) {
	loc, ok := l.located[cpID]
	return loc, ok
}

func call(gw string) gateway.CallRequest {
	return gateway.CallRequest{Target: gateway.SessionRef{CPID: "CP1", GatewayID: gw}}
}

func TestCallToAGatewayThatIsNotAttachedIsNotSent(t *testing.T) {
	be := inproc.New().Backend()
	reply, err := be.Call(context.Background(), call("gw-1"))
	if err != nil {
		t.Fatal(err)
	}
	if reply.Sent != gateway.NotSent {
		t.Errorf("Sent = %v, want NotSent (safe to retry)", reply.Sent)
	}
	if reply.Error == nil || !errors.Is(reply.Error.Err(), ocppj.ErrNotConnected) {
		t.Errorf("error = %+v, want ErrNotConnected", reply.Error)
	}
	if err := be.Send(context.Background(), call("gw-1")); !errors.Is(err, ocppj.ErrNotConnected) {
		t.Errorf("Send: %v, want ErrNotConnected", err)
	}
	if err := be.Control(context.Background(), gateway.ControlRequest{Target: gateway.SessionRef{GatewayID: "gw-1"}}); !errors.Is(err, ocppj.ErrNotConnected) {
		t.Errorf("Control: %v, want ErrNotConnected", err)
	}
}

func TestCallsReachTheNamedGateway(t *testing.T) {
	h := inproc.New()
	a, b := &fakeGateway{name: "a"}, &fakeGateway{name: "b"}
	h.Gateway().Attach("gw-a", a)
	h.Gateway().Attach("gw-b", b)
	be := h.Backend()
	reply, err := be.Call(context.Background(), call("gw-b"))
	if err != nil || reply.Sent != gateway.Answered || string(reply.Payload) != `"b"` {
		t.Fatalf("reply %+v, %v", reply, err)
	}
	if len(a.calls) != 0 || len(b.calls) != 1 {
		t.Errorf("calls a=%d b=%d", len(a.calls), len(b.calls))
	}
	if err := be.Send(context.Background(), call("gw-a")); err != nil || a.sends != 1 {
		t.Errorf("Send: %v, sends %d", err, a.sends)
	}
	// No gateway named and more than one attached: no guess.
	reply, _ = be.Call(context.Background(), call(""))
	if reply.Sent != gateway.NotSent {
		t.Errorf("unnamed target with two gateways: Sent = %v", reply.Sent)
	}
}

func TestUnnamedTargetUsesTheOnlyGateway(t *testing.T) {
	h := inproc.New()
	only := &fakeGateway{name: "only"}
	h.Gateway().Attach("gw-1", only)
	reply, err := h.Backend().Call(context.Background(), call(""))
	if err != nil || reply.Sent != gateway.Answered || len(only.calls) != 1 {
		t.Fatalf("reply %+v, %v, calls %d", reply, err, len(only.calls))
	}
}

// GatewayLink.Attach: "The returned function detaches it." A handle from an
// earlier attach of the same id must not detach the gateway attached since.
func TestStaleDetachKeepsTheNewerGateway(t *testing.T) {
	h := inproc.New()
	old, cur := &fakeGateway{name: "old"}, &fakeGateway{name: "new"}
	detachOld := h.Gateway().Attach("gw-1", old)
	detachNew := h.Gateway().Attach("gw-1", cur)
	detachOld()
	reply, _ := h.Backend().Call(context.Background(), call("gw-1"))
	if string(reply.Payload) != `"new"` {
		t.Fatalf("after stale detach: %+v", reply)
	}
	detachNew()
	reply, _ = h.Backend().Call(context.Background(), call("gw-1"))
	if reply.Sent != gateway.NotSent {
		t.Errorf("after detach: Sent = %v, want NotSent", reply.Sent)
	}
}

// Locate "asks the attached gateways ... for the session of cpID. A gateway
// answers by implementing gateway.Locator."
func TestLocateAsksGatewaysThatImplementLocator(t *testing.T) {
	h := inproc.New()
	h.Gateway().Attach("gw-plain", &fakeGateway{})
	want := gateway.Located{Ref: gateway.SessionRef{CPID: "CP1", GatewayID: "gw-loc", Epoch: 3}, Version: ocppj.V201}
	h.Gateway().Attach("gw-loc", &locatingGateway{fakeGateway{located: map[string]gateway.Located{"CP1": want}}})
	be := h.Backend()
	got, ok, err := be.Locate(context.Background(), "CP1")
	if err != nil || !ok || got.Ref != want.Ref || got.Version != want.Version {
		t.Errorf("Locate(CP1) = %+v, %v, %v", got, ok, err)
	}
	if _, ok, err := be.Locate(context.Background(), "CP9"); ok || err != nil {
		t.Errorf("Locate(CP9) found=%v err=%v, want not found", ok, err)
	}
}

// AttachBackend: "The returned function drains it." Backends counts the
// attached ones.
func TestAttachBackendAndDrain(t *testing.T) {
	h := inproc.New()
	if h.Backends() != 0 {
		t.Fatalf("Backends = %d", h.Backends())
	}
	drain := h.AttachBackend(nopUpstream{}, gateway.BackendInfo{})
	if h.Backends() != 1 {
		t.Fatalf("Backends after attach = %d", h.Backends())
	}
	if err := drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.Backends() != 0 {
		t.Errorf("Backends after drain = %d", h.Backends())
	}
}

type nopUpstream struct{}

func (nopUpstream) Connect(context.Context, gateway.ConnectRequest) (gateway.ConnectReply, error) {
	return gateway.ConnectReply{}, nil
}

func (nopUpstream) Handle(context.Context, gateway.Envelope) (gateway.Reply, error) {
	return gateway.Reply{}, nil
}

func (nopUpstream) Notify(context.Context, gateway.Envelope) error { return nil }
