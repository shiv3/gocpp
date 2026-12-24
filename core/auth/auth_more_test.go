package auth_test

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shiv3/gocpp/core/auth"
	"github.com/stretchr/testify/require"
)

func TestNoneTakesTheChargePointIDFromThePathWhenNotGiven(t *testing.T) {
	tests := []struct {
		name, path, cpID, want string
	}{
		{"explicit id wins", "/ocpp/other", "CP_1", "CP_1"},
		{"last path segment", "/ocpp/CP_9", "", "CP_9"},
		{"nested prefix", "/a/b/c/CP_2", "", "CP_2"},
		{"no slash", "CP_3", "", "CP_3"},
		{"trailing slash gives an empty id", "/ocpp/", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.URL.Path = tc.path
			id, err := auth.None{}.Authenticate(r, tc.cpID)
			require.NoError(t, err)
			require.Equal(t, tc.want, id.CPID)
			require.Equal(t, auth.AuthMethodNone, id.Method)
		})
	}
}

func TestMTLSRequiresAVerifiedPeerCertificate(t *testing.T) {
	called := false
	a := auth.MTLSFromClientCert(func(string, *x509.Certificate) (auth.Identity, error) {
		called = true
		return auth.Identity{}, nil
	})
	for name, state := range map[string]*tls.ConnectionState{
		"plain HTTP":            nil,
		"TLS without peer cert": {},
	} {
		r := httptest.NewRequest(http.MethodGet, "/ocpp/CP_1", nil)
		r.TLS = state
		_, err := a.Authenticate(r, "CP_1")
		require.ErrorIs(t, err, auth.ErrUnauthorized, name)
	}
	require.False(t, called, "the verifier must not run without a client certificate")
}

func TestMTLSVerifierResultIsCompleted(t *testing.T) {
	cert := &x509.Certificate{}
	r := httptest.NewRequest(http.MethodGet, "/ocpp/CP_PATH", nil)
	r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert, {}}}

	var gotID string
	var gotCert *x509.Certificate
	a := auth.MTLSFromClientCert(func(id string, c *x509.Certificate) (auth.Identity, error) {
		gotID, gotCert = id, c
		return auth.Identity{Metadata: map[string]string{"cn": "x"}}, nil
	})

	id, err := a.Authenticate(r, "")
	require.NoError(t, err)
	require.Equal(t, "CP_PATH", gotID, "an empty id is taken from the path")
	require.Same(t, cert, gotCert, "the leaf (first) certificate is verified")
	require.Equal(t, "CP_PATH", id.CPID, "the identity gets the id when the verifier left it empty")
	require.Equal(t, auth.AuthMethodMTLS, id.Method)
	require.Equal(t, map[string]string{"cn": "x"}, id.Metadata)

	// A verifier that sets its own id and method keeps them.
	a = auth.MTLSFromClientCert(func(string, *x509.Certificate) (auth.Identity, error) {
		return auth.Identity{CPID: "FROM_CERT", Method: auth.AuthMethodToken}, nil
	})
	id, err = a.Authenticate(r, "CP_ARG")
	require.NoError(t, err)
	require.Equal(t, auth.Identity{CPID: "FROM_CERT", Method: auth.AuthMethodToken}, id)

	// A verifier error is returned as is and yields no identity.
	boom := errors.New("revoked")
	a = auth.MTLSFromClientCert(func(string, *x509.Certificate) (auth.Identity, error) { return auth.Identity{CPID: "x"}, boom })
	id, err = a.Authenticate(r, "CP_ARG")
	require.ErrorIs(t, err, boom)
	require.Equal(t, auth.Identity{}, id)
}
