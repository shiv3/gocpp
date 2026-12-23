package csms_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/shiv3/gocpp/core/auth"
	"github.com/shiv3/gocpp/csms"
	"github.com/stretchr/testify/require"
)

func refusalServer(t *testing.T) *httptest.Server {
	t.Helper()
	verify := func(cpID, password string) (auth.Identity, error) {
		switch {
		case cpID == "CP_UNKNOWN":
			return auth.Identity{}, fmt.Errorf("lookup %s: %w", cpID, auth.ErrUnknownStation)
		case cpID == "CP_FORBIDDEN":
			return auth.Identity{}, auth.ErrForbidden
		case password != "secret-password-16":
			return auth.Identity{}, auth.ErrUnauthorized
		}
		return auth.Identity{}, nil
	}
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"), csms.WithAuthenticator(auth.BasicAuth(verify)))
	return httptest.NewServer(srv.Handler())
}

func dialWith(t *testing.T, ts *httptest.Server, cpID, password string) (*http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := http.Header{}
	if password != "" {
		h.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(cpID+":"+password)))
	}
	c, resp, err := websocket.Dial(ctx, "ws"+ts.URL[len("http"):]+"/ocpp/"+cpID,
		&websocket.DialOptions{Subprotocols: []string{"ocpp1.6"}, HTTPHeader: h})
	if c != nil {
		_ = c.CloseNow()
	}
	return resp, err
}

// RFC 7235 §3.1: a 401 response MUST carry WWW-Authenticate; OCPP 2.0.1 Part 2
// §A00 (profile 1) shows the 401 challenge before the request with credentials.
func TestUpgradeRefusal_401CarriesABasicChallenge(t *testing.T) {
	ts := refusalServer(t)
	defer ts.Close()
	for _, pw := range []string{"", "wrong"} {
		resp, err := dialWith(t, ts, "CP_1", pw)
		require.Error(t, err)
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		require.Equal(t, `Basic realm="OCPP", charset="UTF-8"`, resp.Header.Get("WWW-Authenticate"))
	}
	resp, err := dialWith(t, ts, "CP_1", "secret-password-16")
	require.NoError(t, err)
	require.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
}

// OCPP-J 1.6 §3.2 / OCPP 2.0.1 Part 4 §3.2: an unrecognised charging station
// identifier SHOULD get 404. ErrForbidden gives 403. Neither carries a challenge.
func TestUpgradeRefusal_UnknownStation404AndForbidden403(t *testing.T) {
	ts := refusalServer(t)
	defer ts.Close()
	resp, err := dialWith(t, ts, "CP_UNKNOWN", "x")
	require.Error(t, err)
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	require.Empty(t, resp.Header.Get("WWW-Authenticate"))

	resp, err = dialWith(t, ts, "CP_FORBIDDEN", "x")
	require.Error(t, err)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	require.Empty(t, resp.Header.Get("WWW-Authenticate"))
}

func TestAuthHTTPStatus(t *testing.T) {
	require.Equal(t, http.StatusNotFound, auth.HTTPStatus(fmt.Errorf("x: %w", auth.ErrUnknownStation)))
	require.Equal(t, http.StatusForbidden, auth.HTTPStatus(auth.ErrForbidden))
	require.Equal(t, http.StatusUnauthorized, auth.HTTPStatus(auth.ErrUnauthorized))
	require.Equal(t, http.StatusUnauthorized, auth.HTTPStatus(fmt.Errorf("other")))
}
