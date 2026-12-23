package csms_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/core/schema"
	"github.com/shiv3/gocpp/csms"
	"github.com/shiv3/gocpp/v201"
	m201 "github.com/shiv3/gocpp/v201/messages"
	p201 "github.com/shiv3/gocpp/v201/profiles"
	"github.com/stretchr/testify/require"
)

// OCPP 2.0.1 Part 4 §4.2.3 Table 7: errorDescription is string[255]. A schema
// rejection used to send the validator's full multi-line message, over 255
// characters, with the schema's file:// URL (the server's working directory).
func TestSchemaRejection_DescriptionIsShortAndLeaksNoPath(t *testing.T) {
	reg := schema.NewRegistry()
	require.NoError(t, v201.RegisterSchemas(reg))
	srv := csms.NewServer(csms.WithSubProtocols("ocpp2.0.1"), csms.WithSchemaRegistry(reg), csms.WithStrictSchema(true))
	require.NoError(t, csms.On(srv, p201.BootNotification,
		func(context.Context, *csms.Conn, m201.BootNotificationRequest) (m201.BootNotificationResponse, error) {
			return m201.BootNotificationResponse{}, nil
		}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/CP1", &websocket.DialOptions{Subprotocols: []string{"ocpp2.0.1"}})
	require.NoError(t, err)
	defer func() { _ = c.CloseNow() }()

	// Several violations at once: wrong types, a missing property, an unknown reason.
	bad := `[2,"b1","BootNotification",{"reason":"Nope","chargingStation":{"model":1,"vendorName":2,"serialNumber":3,"firmwareVersion":4}}]`
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(bad)))
	_, data, err := c.Read(ctx)
	require.NoError(t, err)
	var f []json.RawMessage
	require.NoError(t, json.Unmarshal(data, &f))
	require.Equal(t, "4", string(f[0]))
	var desc string
	require.NoError(t, json.Unmarshal(f[3], &desc))
	require.LessOrEqual(t, len(desc), 255, desc)
	require.NotContains(t, desc, "\n")
	require.NotContains(t, desc, "file:")
	wd, _ := os.Getwd()
	require.False(t, strings.Contains(desc, wd), "the server's directory is not disclosed: %q", desc)
	require.True(t, strings.HasPrefix(desc, "schema violation"), desc)
}

func TestViolationError_Description(t *testing.T) {
	reg := schema.NewRegistry()
	require.NoError(t, v201.RegisterSchemas(reg))
	v, ok := reg.Lookup("2.0.1", "BootNotification", "request")
	require.True(t, ok)
	err := v.Validate([]byte(`{"reason":"PowerUp"}`))
	var ve *schema.ViolationError
	require.ErrorAs(t, err, &ve)
	require.Equal(t, `schema violation (required) at "/": missing "chargingStation"`, ve.Description())

	err = v.Validate([]byte(`{"reason":"PowerUp","chargingStation":{"model":"M","vendorName":7}}`))
	require.ErrorAs(t, err, &ve)
	require.Equal(t, `schema violation (type) at "/chargingStation/vendorName"`, ve.Description())
}
