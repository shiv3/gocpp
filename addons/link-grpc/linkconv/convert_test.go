package linkconv_test

import (
	"testing"
	"time"

	"github.com/shiv3/gocpp/addons/link-grpc/linkconv"
	"github.com/shiv3/gocpp/addons/link-grpc/linkpb"
	"github.com/shiv3/gocpp/gateway"
)

// The relative budget of a call survives the wire (it replaces the absolute
// deadline across hosts whose clocks differ).
func TestCallRequestBudgetRoundTrip(t *testing.T) {
	in := gateway.CallRequest{CallID: "c", Action: "Reset", Deadline: time.Unix(100, 0), Budget: 7 * time.Second}
	out := linkconv.CallReqFromPB(linkconv.CallReqToPB(in))
	if out.Budget != in.Budget {
		t.Fatalf("budget = %v, want %v", out.Budget, in.Budget)
	}
}

// Enum values from a newer peer that do not fit the gateway's uint8 types stay
// unknown: truncation used to turn 257 into 1 (KindCall, NotSent, RoleCaller).
func TestOutOfRangeEnumsStayUnknown(t *testing.T) {
	for _, v := range []uint32{256, 257, 260, 1<<32 - 1} {
		if k := linkconv.EnvFromPB(&linkpb.Envelope{Kind: v}).Kind; k != 255 {
			t.Errorf("kind %d decoded as %v", v, k)
		}
		if k := linkconv.KindFromPB(v); k != 255 {
			t.Errorf("KindFromPB(%d) = %v", v, k)
		}
		if s := linkconv.CallRepFromPB(&linkpb.CallReply{Sent: v}).Sent; s != 255 {
			t.Errorf("sent %d decoded as %v", v, s)
		}
		if r := linkconv.InfoBackendFromPB(&linkpb.BackendInfo{Role: v}).Role; r != 255 {
			t.Errorf("role %d decoded as %v", v, r)
		}
	}
	if k := linkconv.EnvFromPB(&linkpb.Envelope{Kind: uint32(gateway.KindOrphanResult)}).Kind; k != gateway.KindOrphanResult {
		t.Errorf("in-range kind changed: %v", k)
	}
}
