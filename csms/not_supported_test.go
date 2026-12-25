package csms_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/csms"
	"github.com/stretchr/testify/require"
)

// OCPP-J 1.6 §4.2.3 and OCPP 2.0.1 Part 4 §4.3 Table 8: NotImplemented is
// "Requested Action is not known by receiver", NotSupported "Requested Action is
// recognized but not supported by the receiver". An action the negotiated
// version defines, sent to a server without a handler for it, is recognised.
func TestUnhandledAction_NotSupportedVersusNotImplemented(t *testing.T) {
	cases := []struct {
		sub, action, want string
	}{
		{"ocpp1.6", "DataTransfer", "NotSupported"},
		{"ocpp1.6", "TransactionEvent", "NotImplemented"}, // a 2.x action
		{"ocpp1.6", "Invented", "NotImplemented"},
		{"ocpp2.0.1", "DataTransfer", "NotSupported"},
		{"ocpp2.0.1", "StartTransaction", "NotImplemented"}, // a 1.6 action
		{"ocpp2.1", "AFRRSignal", "NotSupported"},
	}
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6", "ocpp2.0.1", "ocpp2.1"))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	for _, c := range cases {
		t.Run(c.sub+"/"+c.action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP1", &websocket.DialOptions{Subprotocols: []string{c.sub}})
			require.NoError(t, err)
			defer func() { _ = conn.CloseNow() }()
			require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte(`[2,"u1","`+c.action+`",{}]`)))
			_, data, err := conn.Read(ctx)
			require.NoError(t, err)
			var f []json.RawMessage
			require.NoError(t, json.Unmarshal(data, &f))
			var code string
			require.NoError(t, json.Unmarshal(f[2], &code))
			require.Equal(t, c.want, code, string(data))
		})
	}
}
