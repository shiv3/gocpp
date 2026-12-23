package cp_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/security"
	"github.com/shiv3/gocpp/cp"
	"github.com/shiv3/gocpp/csms"
	"github.com/stretchr/testify/require"
)

// OCPP 2.0.1 Part 2 A00.FR.309/A00.FR.510: the CSMS certificate names the
// FQDN in the subject Common Name, and the station SHALL verify it. A cp.Client
// with Go's default verification refuses such a certificate; with
// security.ClientConfig it connects (security profile 2).
func TestClient_SecurityProfile2_CommonNameOnlyCSMSCertificate(t *testing.T) {
	const host = "csms.example.com"
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Root", Organization: []string{"CSO"}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, caKey.Public(), caKey)
	require.NoError(t, err)
	ca, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leafTmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host, Organization: []string{"CSO"}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca, key.Public(), caKey)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(ca)

	srvTLS, err := security.ServerConfig(security.ProfileTLSBasicAuth, security.ServerOptions{
		Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: key}}})
	require.NoError(t, err)
	srv := csms.NewServer(csms.WithSubProtocols("ocpp1.6"))
	ts := httptest.NewUnstartedServer(srv.Handler())
	ts.TLS = srvTLS
	ts.StartTLS()
	defer ts.Close()
	url := "wss" + ts.URL[len("https"):] + "/ocpp/CP1"

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	plain := cp.NewClient("CP1", url, cp.WithSubProtocols("ocpp1.6"),
		cp.WithTLSConfig(&tls.Config{RootCAs: roots, ServerName: host, MinVersion: tls.VersionTLS12}))
	err = plain.Connect(ctx)
	require.ErrorContains(t, err, "legacy Common Name")
	plain.Close()

	cliTLS, err := security.ClientConfig(security.ProfileTLSBasicAuth, security.ClientOptions{RootCAs: roots, CSMSHost: host})
	require.NoError(t, err)
	c := cp.NewClient("CP1", url, cp.WithSubProtocols("ocpp1.6"), cp.WithTLSConfig(cliTLS))
	require.NoError(t, c.Connect(ctx))
	require.True(t, c.IsConnected())
	c.Close()
}
