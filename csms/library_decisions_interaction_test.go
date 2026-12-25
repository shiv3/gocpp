package csms_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/core/dispatcher"
	"github.com/shiv3/gocpp/core/schema"
	"github.com/shiv3/gocpp/cp"
	"github.com/shiv3/gocpp/csms"
	m16 "github.com/shiv3/gocpp/v16/messages"
	p16 "github.com/shiv3/gocpp/v16/profiles"
	"github.com/shiv3/gocpp/v201"
	m201 "github.com/shiv3/gocpp/v201/messages"
	p201 "github.com/shiv3/gocpp/v201/profiles"
	"github.com/stretchr/testify/require"
)

func dialLD(t *testing.T, ts *httptest.Server, sub string) (*websocket.Conn, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	c, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP1", &websocket.DialOptions{Subprotocols: []string{sub}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.CloseNow() })
	return c, ctx
}

func readFrame(ctx context.Context, t *testing.T, c *websocket.Conn) []json.RawMessage {
	t.Helper()
	_, data, err := c.Read(ctx)
	require.NoError(t, err)
	var f []json.RawMessage
	require.NoError(t, json.Unmarshal(data, &f))
	return f
}

// WithOrderedInbound and WithRejectDuplicateCalls together: a duplicate of a
// CALL that is still waiting in the inbound queue behind a slow handler is
// refused at once (the id is claimed when the frame arrives, not when its
// handler starts), the other CALLs run once each and are answered in arrival
// order.
func TestOrderedInbound_WithRejectDuplicateCalls(t *testing.T) {
	var runs atomic.Int64
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"), csms.WithOrderedInbound(), csms.WithRejectDuplicateCalls())
	require.NoError(t, csms.On(srv, p16.StatusNotification,
		func(_ context.Context, _ *csms.Conn, req m16.StatusNotificationRequest) (m16.StatusNotificationResponse, error) {
			runs.Add(1)
			if req.ConnectorID == 1 {
				time.Sleep(300 * time.Millisecond)
			}
			return m16.StatusNotificationResponse{}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c, ctx := dialLD(t, ts, "ocpp1.6")
	const slow = `[2,"slow","StatusNotification",{"connectorId":1,"errorCode":"NoError","status":"Charging"}]`
	const queued = `[2,"queued","StatusNotification",{"connectorId":2,"errorCode":"NoError","status":"Available"}]`
	for _, f := range []string{slow, queued, queued, slow} { // the last two repeat ids that are still held
		require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(f)))
	}
	var order []string
	for i := 0; i < 4; i++ {
		f := readFrame(ctx, t, c)
		var id string
		require.NoError(t, json.Unmarshal(f[1], &id))
		order = append(order, string(f[0])+":"+id)
		if string(f[0]) == "4" {
			require.Equal(t, `"GenericError"`, string(f[2]))
		}
	}
	// The two duplicates are refused while the first CALL runs; then the
	// originals are answered one after the other, in arrival order.
	require.ElementsMatch(t, []string{"4:queued", "4:slow"}, order[:2])
	require.Equal(t, []string{"3:slow", "3:queued"}, order[2:])
	require.EqualValues(t, 2, runs.Load(), "each original ran once")
}

// WithOrderedInbound and the NotSupported answer: a defined action without a
// handler is answered in arrival order too, after the slow handler before it,
// not ahead of it.
func TestOrderedInbound_NotSupportedKeepsArrivalOrder(t *testing.T) {
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"), csms.WithOrderedInbound())
	require.NoError(t, csms.On(srv, p16.StatusNotification,
		func(context.Context, *csms.Conn, m16.StatusNotificationRequest) (m16.StatusNotificationResponse, error) {
			time.Sleep(300 * time.Millisecond)
			return m16.StatusNotificationResponse{}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	c, ctx := dialLD(t, ts, "ocpp1.6")
	for _, f := range []string{
		`[2,"slow","StatusNotification",{"connectorId":1,"errorCode":"NoError","status":"Charging"}]`,
		`[2,"nohandler","DataTransfer",{"vendorId":"x"}]`,
		`[2,"unknown","Invented",{}]`,
	} {
		require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(f)))
	}
	type ans struct{ typ, id, code string }
	var got []ans
	for i := 0; i < 3; i++ {
		f := readFrame(ctx, t, c)
		var a ans
		a.typ = string(f[0])
		require.NoError(t, json.Unmarshal(f[1], &a.id))
		if a.typ == "4" {
			require.NoError(t, json.Unmarshal(f[2], &a.code))
		}
		got = append(got, a)
	}
	require.Equal(t, []ans{{"3", "slow", ""}, {"4", "nohandler", "NotSupported"}, {"4", "unknown", "NotImplemented"}}, got)
}

// WithValidation (GARCH-01) with the short schema description (GARCH-03) and the
// generated enum constants (GARCH-02): a message built from the constants passes
// strict validation on both sides, and an unknown enum value is refused with a
// one-line description that names the field.
func TestWithValidation_ShortDescriptionAndEnumConstants(t *testing.T) {
	reg := schema.NewRegistry()
	require.NoError(t, v201.RegisterSchemas(reg))
	srv := csms.NewServer(csms.WithSubProtocols("ocpp2.0.1"), csms.WithValidation(reg, dispatcher.SchemaModeStrict))
	require.NoError(t, csms.On(srv, p201.BootNotification,
		func(_ context.Context, _ *csms.Conn, req m201.BootNotificationRequest) (m201.BootNotificationResponse, error) {
			require.True(t, m201.BootReasonEnumType(req.Reason).Valid())
			return m201.BootNotificationResponse{
				CurrentTime: time.Now().UTC(), Interval: 300, Status: m201.RegistrationStatusEnumTypeAccepted,
			}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	client := cp.NewClient("CP1", "ws"+ts.URL[len("http"):]+"/ocpp/CP1",
		cp.WithSubProtocols("ocpp2.0.1"), cp.WithValidation(reg, dispatcher.SchemaModeStrict))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, client.Connect(ctx))
	defer client.Close()
	resp, err := cp.Call(ctx, client, p201.BootNotification, m201.BootNotificationRequest{
		Reason:          m201.BootReasonEnumTypePowerUp,
		ChargingStation: m201.ChargingStationType{Model: "M", VendorName: "V"},
	})
	require.NoError(t, err)
	require.Equal(t, m201.RegistrationStatusEnumTypeAccepted, resp.Status)

	c, rctx := dialLD(t, ts, "ocpp2.0.1")
	bad := `[2,"b1","BootNotification",{"reason":"NotAReason","chargingStation":{"model":"M","vendorName":"V"}}]`
	require.NoError(t, c.Write(rctx, websocket.MessageText, []byte(bad)))
	f := readFrame(rctx, t, c)
	require.Equal(t, "4", string(f[0]))
	var desc string
	require.NoError(t, json.Unmarshal(f[3], &desc))
	require.LessOrEqual(t, len(desc), 255)
	require.Contains(t, desc, "/reason")
	require.False(t, strings.ContainsAny(desc, "\n") || strings.Contains(desc, "file:"), desc)
}
