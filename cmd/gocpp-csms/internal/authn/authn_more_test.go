package authn

import (
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shiv3/gocpp/core/auth"
	"github.com/stretchr/testify/require"
)

func tlsRequest(cn string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/ocpp/CP1", nil)
	r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Subject: pkix.Name{CommonName: cn}}}}
	return r
}

// Security profile 3 (OCPP 2.0.1 Part 2 A00): the certificate identifies the charge point.
func TestCertMatchesCPID(t *testing.T) {
	a := CertMatchesCPID()
	id, err := a.Authenticate(tlsRequest("CP1"), "CP1")
	require.NoError(t, err)
	require.Equal(t, auth.Identity{CPID: "CP1", Method: auth.AuthMethodMTLS, Credential: "CP1"}, id)

	_, err = a.Authenticate(tlsRequest("OTHER"), "CP1")
	require.ErrorIs(t, err, auth.ErrUnauthorized, "a certificate for another charge point is refused")

	_, err = a.Authenticate(httptest.NewRequest(http.MethodGet, "/ocpp/CP1", nil), "CP1")
	require.ErrorIs(t, err, auth.ErrUnauthorized, "no TLS at all")

	// The id is taken from the path when the caller passes none.
	id, err = a.Authenticate(tlsRequest("CP1"), "")
	require.NoError(t, err)
	require.Equal(t, "CP1", id.CPID)
}

type stub struct {
	id  auth.Identity
	err error
	n   *int
}

func (s stub) Authenticate(*http.Request, string) (auth.Identity, error) {
	if s.n != nil {
		*s.n++
	}
	return s.id, s.err
}

func TestAll(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/ocpp/CP1", nil)

	id, err := All().Authenticate(r, "CP1")
	require.NoError(t, err)
	require.Equal(t, auth.AuthMethodNone, id.Method, "no authenticator accepts everything")

	one := stub{id: auth.Identity{CPID: "CP1", Method: auth.AuthMethodBasic}}
	require.Equal(t, one, All(one), "a single authenticator is returned as is")

	basic := stub{id: auth.Identity{CPID: "CP1", Method: auth.AuthMethodBasic, Metadata: map[string]string{"a": "1", "shared": "first"}}}
	mtls := stub{id: auth.Identity{CPID: "CP1", Method: auth.AuthMethodMTLS, Metadata: map[string]string{"b": "2", "shared": "second"}}}
	id, err = All(basic, mtls).Authenticate(r, "CP1")
	require.NoError(t, err)
	require.Equal(t, auth.AuthMethodBasic, id.Method, "the identity is the first one's")
	require.Equal(t, map[string]string{"a": "1", "b": "2", "shared": "second"}, id.Metadata, "metadata of all is merged, later wins")

	// Without metadata on the first identity the merged map is created.
	id, err = All(stub{id: auth.Identity{CPID: "CP1"}}, mtls).Authenticate(r, "CP1")
	require.NoError(t, err)
	require.Equal(t, map[string]string{"b": "2", "shared": "second"}, id.Metadata)

	// Every authenticator must pass; the first failure stops the chain.
	n := 0
	failing := stub{err: auth.ErrUnauthorized}
	counted := stub{id: auth.Identity{CPID: "CP1"}, n: &n}
	_, err = All(failing, counted).Authenticate(r, "CP1")
	require.ErrorIs(t, err, auth.ErrUnauthorized)
	require.Zero(t, n, "later authenticators are not consulted after a failure")
	_, err = All(counted, failing).Authenticate(r, "CP1")
	require.ErrorIs(t, err, auth.ErrUnauthorized)

	// An identity without a charge point id cannot be admitted.
	_, err = All(stub{id: auth.Identity{}}, stub{id: auth.Identity{CPID: "x"}}).Authenticate(r, "CP1")
	require.ErrorContains(t, err, "no charge point id")
}
