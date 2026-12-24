package linkconv_test

import (
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/shiv3/gocpp/addons/link-grpc/linkconv"
	"github.com/shiv3/gocpp/addons/link-grpc/linkpb"
	"github.com/shiv3/gocpp/gateway"
)

// FuzzLinkDecode decodes arbitrary bytes as the link messages a peer sends and
// converts them to gateway types. Conversion never panics, is stable (a value
// converted back and forth again encodes the same; proto.Equal, so an empty
// and a nil map are alike), and a wire value out of the range of the gateway
// type never turns into a different, defined value.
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
			stable(t, linkconv.EnvToPB(e), linkconv.EnvToPB(linkconv.EnvFromPB(linkconv.EnvToPB(e))))
		case 1:
			var pb linkpb.Reply
			if proto.Unmarshal(raw, &pb) != nil {
				return
			}
			r := linkconv.ReplyFromPB(&pb)
			stable(t, linkconv.ReplyToPB(r), linkconv.ReplyToPB(linkconv.ReplyFromPB(linkconv.ReplyToPB(r))))
		case 2:
			var pb linkpb.CallReply
			if proto.Unmarshal(raw, &pb) != nil {
				return
			}
			r := linkconv.CallRepFromPB(&pb)
			if r.Sent != gateway.SentUnknown && r.Sent <= gateway.Answered && uint32(r.Sent) != pb.Sent {
				t.Fatalf("wire sent %d decoded as %v", pb.Sent, r.Sent)
			}
			stable(t, linkconv.CallRepToPB(r), linkconv.CallRepToPB(linkconv.CallRepFromPB(linkconv.CallRepToPB(r))))
		case 3:
			var pb linkpb.BackendInfo
			if proto.Unmarshal(raw, &pb) != nil {
				return
			}
			b := linkconv.InfoBackendFromPB(&pb)
			if b.Role <= gateway.RoleCaller && uint32(b.Role) != pb.Role {
				t.Fatalf("wire role %d decoded as %v", pb.Role, b.Role)
			}
			stable(t, linkconv.InfoBackendToPB(b), linkconv.InfoBackendToPB(linkconv.InfoBackendFromPB(linkconv.InfoBackendToPB(b))))
		case 4:
			var pb linkpb.ConnectReply
			if proto.Unmarshal(raw, &pb) != nil {
				return
			}
			r := linkconv.ConnectRepFromPB(&pb)
			stable(t, linkconv.ConnectRepToPB(r), linkconv.ConnectRepToPB(linkconv.ConnectRepFromPB(linkconv.ConnectRepToPB(r))))
		}
	})
}

func stable(t *testing.T, a, b proto.Message) {
	t.Helper()
	if !proto.Equal(a, b) {
		t.Fatalf("conversion not stable:\n%v\n%v", a, b)
	}
}
