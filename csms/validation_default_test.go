package csms_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/core/dispatcher"
	"github.com/shiv3/gocpp/core/schema"
	"github.com/shiv3/gocpp/csms"
	"github.com/shiv3/gocpp/v16"
	m16 "github.com/shiv3/gocpp/v16/messages"
	p16 "github.com/shiv3/gocpp/v16/profiles"
	"github.com/stretchr/testify/require"
)

// statusWithoutConnector misses the required connectorId (OCPP 1.6
// StatusNotification.req) and spells "status" in upper case.
const statusWithoutConnector = `[2,"s1","StatusNotification",{"STATUS":"Faulted","errorCode":"GroundFailure"}]`

func validationRig(t *testing.T, opts ...csms.Option) (*websocket.Conn, *atomic.Value, *atomic.Int64, func()) {
	t.Helper()
	var got atomic.Value
	var runs atomic.Int64
	srv := csms.NewServer(append([]csms.Option{csms.WithSubProtocols("ocpp1.6")}, opts...)...)
	require.NoError(t, csms.On(srv, p16.StatusNotification,
		func(_ context.Context, _ *csms.Conn, req m16.StatusNotificationRequest) (m16.StatusNotificationResponse, error) {
			runs.Add(1)
			got.Store(req)
			return m16.StatusNotificationResponse{}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP1", &websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}})
	require.NoError(t, err)
	return c, &got, &runs, func() { _ = c.CloseNow(); ts.Close() }
}

func exchange(t *testing.T, c *websocket.Conn, frame string) []json.RawMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(frame)))
	_, data, err := c.Read(ctx)
	require.NoError(t, err)
	var f []json.RawMessage
	require.NoError(t, json.Unmarshal(data, &f))
	return f
}

// The library default validates nothing: the missing required connectorId
// reaches the handler as 0 ("the charge point as a whole" in OCPP 1.6), the
// wrong-case key is matched case-insensitively, and the message is answered
// CALLRESULT. OCPP-J 1.6 §4.2.3 lists OccurrenceConstraintViolation for a
// missing mandatory field. This pins the default (validation off); the
// maintainer decides whether it changes (audit GARCH-01).
func TestValidation_DefaultOffDecodesMissingRequiredAsZero(t *testing.T) {
	c, got, _, done := validationRig(t)
	defer done()
	f := exchange(t, c, statusWithoutConnector)
	require.Equal(t, "3", string(f[0]), "answered CALLRESULT")
	req := got.Load().(m16.StatusNotificationRequest)
	require.Zero(t, req.ConnectorID, "silent zero for the missing connectorId")
	require.EqualValues(t, "Faulted", req.Status, `"STATUS" matched case-insensitively`)
}

// WithValidation(reg, strict) rejects it with the 1.6 spelling of
// OccurrenceConstraintViolation and does not run the handler.
func TestValidation_WithValidationStrictRejectsMissingRequired(t *testing.T) {
	reg := schema.NewRegistry()
	require.NoError(t, v16.RegisterSchemas(reg))
	c, _, runs, done := validationRig(t, csms.WithValidation(reg, dispatcher.SchemaModeStrict))
	defer done()
	f := exchange(t, c, statusWithoutConnector)
	require.Equal(t, "4", string(f[0]))
	require.Equal(t, `"OccurenceConstraintViolation"`, string(f[2]))
	require.Zero(t, runs.Load())

	f = exchange(t, c, `[2,"s2","StatusNotification",{"connectorId":1,"status":"Available","errorCode":"NoError"}]`)
	require.Equal(t, "3", string(f[0]))
	require.EqualValues(t, 1, runs.Load())
}

// Lenient (the README's production recommendation) rejects the missing
// required field too.
func TestValidation_WithValidationLenientRejectsMissingRequired(t *testing.T) {
	reg := schema.NewRegistry()
	require.NoError(t, v16.RegisterSchemas(reg))
	c, _, runs, done := validationRig(t, csms.WithValidation(reg, dispatcher.SchemaModeLenient))
	defer done()
	f := exchange(t, c, statusWithoutConnector)
	require.Equal(t, "4", string(f[0]))
	require.Zero(t, runs.Load())
}

// A mode without a registry validates nothing; NewServer says so once.
func TestValidation_ModeWithoutRegistryIsLogged(t *testing.T) {
	var buf bytes.Buffer
	l := slog.New(slog.NewTextHandler(&buf, nil))
	csms.NewServer(csms.WithLogger(l), csms.WithStrictSchema(true))
	require.Contains(t, buf.String(), "without a schema registry")

	buf.Reset()
	csms.NewServer(csms.WithLogger(l))
	require.Empty(t, buf.String(), "the plain default logs nothing")
}
