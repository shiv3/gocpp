package linkconv_test

import (
	"reflect"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/shiv3/gocpp/addons/link-grpc/linkconv"
	"github.com/shiv3/gocpp/addons/link-grpc/linkpb"
	"github.com/shiv3/gocpp/gateway"
)

// FuzzLinkDecode decodes arbitrary bytes as the link messages a peer sends and
// converts them to gateway types. Conversion never panics, is stable (a value
// converted back and forth again is unchanged), and a wire value out of the
// range of the gateway type never turns into a different, defined value.
func FuzzLinkDecode(f *testing.F) {
	type seed struct {
		sel uint8
		m   proto.Message
	}
	seeds := []seed{
		{0, linkconv.EnvToPB(gateway.Envelope{Kind: gateway.KindCall, MsgID: "m", Action: "Heartbeat", Payload: []byte(`{}`),
			Open: &gateway.SessionInfo{RequestHeader: map[string][]string{"A": {"b"}}}, Route: &gateway.Route{Pool: "p"},
			Error: &gateway.WireError{Kind: gateway.ErrKindCallError, Code: "X", Details: map[string]any{"a": 1.0}}})},
		{1, linkconv.ReplyToPB(gateway.Reply{Payload: []byte(`{}`)})},
		{2, linkconv.CallRepToPB(gateway.CallReply{Sent: gateway.Answered})},
		{3, linkconv.InfoBackendToPB(gateway.BackendInfo{ID: "b", Role: gateway.RoleCaller, Proto: gateway.ProtoRange{Min: 1, Max: 2}})},
		{4, linkconv.ConnectRepToPB(gateway.ConnectReply{Reject: &gateway.Rejection{Status: 403, Message: "no"}, Timeouts: &gateway.Timeouts{CallTimeout: 5}})},
	}
	for _, s := range seeds {
		b, err := proto.Marshal(s.m)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(s.sel, b)
	}
	f.Fuzz(func(t *testing.T, sel uint8, raw []byte) {
		switch sel % 5 {
		case 0:
			var pb linkpb.Envelope
			if proto.Unmarshal(raw, &pb) != nil {
				return
			}
			e := linkconv.EnvFromPB(&pb)
			if e.Kind >= gateway.KindCall && e.Kind <= gateway.KindOrphanResult && uint32(e.Kind) != pb.Kind {
				t.Fatalf("wire kind %d decoded as %v", pb.Kind, e.Kind)
			}
			if e2 := linkconv.EnvFromPB(linkconv.EnvToPB(e)); !reflect.DeepEqual(e, e2) {
				t.Fatalf("envelope not stable:\n%#v\n%#v", e, e2)
			}
		case 1:
			var pb linkpb.Reply
			if proto.Unmarshal(raw, &pb) != nil {
				return
			}
			r := linkconv.ReplyFromPB(&pb)
			if r2 := linkconv.ReplyFromPB(linkconv.ReplyToPB(r)); !reflect.DeepEqual(r, r2) {
				t.Fatalf("reply not stable:\n%#v\n%#v", r, r2)
			}
		case 2:
			var pb linkpb.CallReply
			if proto.Unmarshal(raw, &pb) != nil {
				return
			}
			r := linkconv.CallRepFromPB(&pb)
			if r.Sent != gateway.SentUnknown && r.Sent <= gateway.Answered && uint32(r.Sent) != pb.Sent {
				t.Fatalf("wire sent %d decoded as %v", pb.Sent, r.Sent)
			}
			if r2 := linkconv.CallRepFromPB(linkconv.CallRepToPB(r)); !reflect.DeepEqual(r, r2) {
				t.Fatalf("call reply not stable:\n%#v\n%#v", r, r2)
			}
		case 3:
			var pb linkpb.BackendInfo
			if proto.Unmarshal(raw, &pb) != nil {
				return
			}
			b := linkconv.InfoBackendFromPB(&pb)
			if b.Role <= gateway.RoleCaller && uint32(b.Role) != pb.Role {
				t.Fatalf("wire role %d decoded as %v", pb.Role, b.Role)
			}
			if b2 := linkconv.InfoBackendFromPB(linkconv.InfoBackendToPB(b)); !reflect.DeepEqual(b, b2) {
				t.Fatalf("backend info not stable:\n%#v\n%#v", b, b2)
			}
		case 4:
			var pb linkpb.ConnectReply
			if proto.Unmarshal(raw, &pb) != nil {
				return
			}
			r := linkconv.ConnectRepFromPB(&pb)
			if r2 := linkconv.ConnectRepFromPB(linkconv.ConnectRepToPB(r)); !reflect.DeepEqual(r, r2) {
				t.Fatalf("connect reply not stable:\n%#v\n%#v", r, r2)
			}
		}
	})
}
