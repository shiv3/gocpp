package security_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/security"
	"github.com/stretchr/testify/require"
)

type pki struct {
	caCert *x509.Certificate
	caKey  crypto.Signer
	pool   *x509.CertPool
}

func newPKI(t *testing.T) *pki {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test Root", Organization: []string{"CSO"}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	require.NoError(t, err)
	ca, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return &pki{caCert: ca, caKey: key, pool: pool}
}

// issue signs a leaf for key with subject CN/O only (no subjectAltName), as
// OCPP 2.0.1 Part 2 A00.FR.510/511 describe the CSMS and station certificates.
func (p *pki) issue(t *testing.T, key crypto.Signer, cn string, usage x509.ExtKeyUsage, dns ...string) tls.Certificate {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn, Organization: []string{"CSO"}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: []x509.ExtKeyUsage{usage},
		DNSNames: dns,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.caCert, key.Public(), p.caKey)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

func ecKey(t *testing.T) crypto.Signer {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return k
}

func rsaKey(t *testing.T, bits int) crypto.Signer {
	k, err := rsa.GenerateKey(rand.Reader, bits)
	require.NoError(t, err)
	return k
}

// handshake runs one TLS handshake over loopback TCP and returns the client's
// and the server's error and the client's negotiated state.
func handshake(t *testing.T, server, client *tls.Config) (st tls.ConnectionState, cliErr, srvErr error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer func() { _ = c.Close() }()
		srv := tls.Server(c, server)
		_ = srv.SetDeadline(time.Now().Add(5 * time.Second))
		done <- srv.Handshake()
	}()
	raw, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	defer func() { _ = raw.Close() }()
	cli := tls.Client(raw, client)
	_ = cli.SetDeadline(time.Now().Add(5 * time.Second))
	cliErr = cli.Handshake()
	if cliErr != nil {
		_ = raw.Close()
	}
	srvErr = <-done
	return cli.ConnectionState(), cliErr, srvErr
}

const fqdn = "csms.example.com"

// A00.FR.309: the station SHALL verify that the commonName matches the CSMS
// FQDN; A00.FR.510: the CSMS certificate carries the FQDN in CN. Go's default
// verification rejects such a certificate ("relies on legacy Common Name").
func TestClientConfig_AcceptsCommonNameOnlyCSMSCertificate(t *testing.T) {
	p := newPKI(t)
	srvCert := p.issue(t, ecKey(t), fqdn, x509.ExtKeyUsageServerAuth)
	srvCfg, err := security.ServerConfig(security.ProfileTLSBasicAuth, security.ServerOptions{Certificates: []tls.Certificate{srvCert}})
	require.NoError(t, err)

	_, cliErr, _ := handshake(t, srvCfg, &tls.Config{RootCAs: p.pool, ServerName: fqdn, MinVersion: tls.VersionTLS12})
	require.ErrorContains(t, cliErr, "legacy Common Name", "Go's default refuses a CN-only certificate")

	cliCfg, err := security.ClientConfig(security.ProfileTLSBasicAuth, security.ClientOptions{RootCAs: p.pool, CSMSHost: fqdn})
	require.NoError(t, err)
	st, cliErr, srvErr := handshake(t, srvCfg, cliCfg)
	require.NoError(t, cliErr)
	require.NoError(t, srvErr)
	require.GreaterOrEqual(t, st.Version, uint16(tls.VersionTLS12))
}

// A00.FR.308/310/311: a wrong name or an untrusted path ends the handshake.
func TestClientConfig_RejectsWrongNameAndUntrustedRoot(t *testing.T) {
	p := newPKI(t)
	srvCfg, err := security.ServerConfig(security.ProfileTLSBasicAuth, security.ServerOptions{
		Certificates: []tls.Certificate{p.issue(t, ecKey(t), "other.example.com", x509.ExtKeyUsageServerAuth)}})
	require.NoError(t, err)
	cliCfg, err := security.ClientConfig(security.ProfileTLSBasicAuth, security.ClientOptions{RootCAs: p.pool, CSMSHost: fqdn})
	require.NoError(t, err)
	_, cliErr, _ := handshake(t, srvCfg, cliCfg)
	require.ErrorContains(t, cliErr, `names "other.example.com"`)

	other := newPKI(t)
	cliCfg, err = security.ClientConfig(security.ProfileTLSBasicAuth, security.ClientOptions{RootCAs: other.pool, CSMSHost: "other.example.com"})
	require.NoError(t, err)
	_, cliErr, _ = handshake(t, srvCfg, cliCfg)
	require.ErrorContains(t, cliErr, "certificate path")

	// A station certificate (clientAuth only) is no CSMS certificate.
	srvCfg2, err := security.ServerConfig(security.ProfileTLSBasicAuth, security.ServerOptions{
		Certificates: []tls.Certificate{p.issue(t, ecKey(t), fqdn, x509.ExtKeyUsageClientAuth)}})
	require.NoError(t, err)
	cliCfg, err = security.ClientConfig(security.ProfileTLSBasicAuth, security.ClientOptions{RootCAs: p.pool, CSMSHost: fqdn})
	require.NoError(t, err)
	_, cliErr, _ = handshake(t, srvCfg2, cliCfg)
	require.ErrorContains(t, cliErr, "certificate path")
}

// A SAN certificate whose CN is not the host still passes through the SAN.
func TestCheckCSMSName_SANFallback(t *testing.T) {
	p := newPKI(t)
	c := p.issue(t, ecKey(t), "Some CSMS", x509.ExtKeyUsageServerAuth, fqdn)
	require.NoError(t, security.CheckCSMSName(c.Leaf, fqdn))
	require.NoError(t, security.CheckCSMSName(c.Leaf, "CSMS.example.com."))
	require.Error(t, security.CheckCSMSName(c.Leaf, "x.example.com"))
	cn := p.issue(t, ecKey(t), fqdn, x509.ExtKeyUsageServerAuth)
	require.NoError(t, security.CheckCSMSName(cn.Leaf, "CSMS.EXAMPLE.COM"))
}

// A00.FR.318: the CSMS SHALL support TLS_RSA_WITH_AES_128_GCM_SHA256 and
// TLS_RSA_WITH_AES_256_GCM_SHA384; A00.FR.319 lets a station support only
// these. Go's default server configuration refuses such a station.
func TestServerConfig_ServesRSAOnlyStation(t *testing.T) {
	p := newPKI(t)
	rsaCert := p.issue(t, rsaKey(t, 2048), fqdn, x509.ExtKeyUsageServerAuth)
	ecCert := p.issue(t, ecKey(t), fqdn, x509.ExtKeyUsageServerAuth)
	for _, suite := range []uint16{tls.TLS_RSA_WITH_AES_128_GCM_SHA256, tls.TLS_RSA_WITH_AES_256_GCM_SHA384} {
		station := func() *tls.Config {
			c, err := security.ClientConfig(security.ProfileTLSBasicAuth, security.ClientOptions{RootCAs: p.pool, CSMSHost: fqdn})
			require.NoError(t, err)
			c.CipherSuites = []uint16{suite}
			c.MaxVersion = tls.VersionTLS12
			return c
		}
		_, _, srvErr := handshake(t, &tls.Config{Certificates: []tls.Certificate{rsaCert}, MinVersion: tls.VersionTLS12}, station())
		require.Error(t, srvErr, "Go's default server has TLS_RSA off")

		// Even with the suites listed, crypto/tls's own certificate selection
		// checks the SNI name against SANs only and so hands the RSA-only
		// station the ECDSA certificate of a CN-only pair.
		plain := &tls.Config{Certificates: []tls.Certificate{ecCert, rsaCert}, CipherSuites: security.CipherSuites(), MinVersion: tls.VersionTLS12}
		_, _, srvErr = handshake(t, plain, station())
		require.Error(t, srvErr)

		srvCfg, err := security.ServerConfig(security.ProfileTLSBasicAuth, security.ServerOptions{Certificates: []tls.Certificate{ecCert, rsaCert}})
		require.NoError(t, err)
		st, cliErr, srvErr := handshake(t, srvCfg, station())
		require.NoError(t, cliErr)
		require.NoError(t, srvErr)
		require.Equal(t, suite, st.CipherSuite)
	}
	// The ECDHE_ECDSA pair of A00.FR.318 with the ECDSA certificate.
	for _, suite := range []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384} {
		srvCfg, err := security.ServerConfig(security.ProfileTLSBasicAuth, security.ServerOptions{Certificates: []tls.Certificate{ecCert, rsaCert}})
		require.NoError(t, err)
		c, err := security.ClientConfig(security.ProfileTLSBasicAuth, security.ClientOptions{RootCAs: p.pool, CSMSHost: fqdn})
		require.NoError(t, err)
		c.CipherSuites, c.MaxVersion = []uint16{suite}, tls.VersionTLS12
		st, cliErr, srvErr := handshake(t, srvCfg, c)
		require.NoError(t, cliErr)
		require.NoError(t, srvErr)
		require.Equal(t, suite, st.CipherSuite)
	}
}

// A00.FR.313: TLS 1.2 or above only.
func TestServerConfig_RefusesTLS11(t *testing.T) {
	p := newPKI(t)
	srvCfg, err := security.ServerConfig(security.ProfileTLSBasicAuth, security.ServerOptions{
		Certificates: []tls.Certificate{p.issue(t, ecKey(t), fqdn, x509.ExtKeyUsageServerAuth)}})
	require.NoError(t, err)
	_, _, srvErr := handshake(t, srvCfg, &tls.Config{MaxVersion: tls.VersionTLS11, InsecureSkipVerify: true}) //nolint:gosec // test peer
	require.Error(t, srvErr)
}

// Profile 3 (A00.FR.401-403): the station certificate is required and verified;
// CheckStationCertificate checks O and CN (A00.FR.404/405).
func TestProfile3_ClientCertificate(t *testing.T) {
	p := newPKI(t)
	srvCfg, err := security.ServerConfig(security.ProfileTLSClientCert, security.ServerOptions{
		Certificates: []tls.Certificate{p.issue(t, ecKey(t), fqdn, x509.ExtKeyUsageServerAuth)}, ClientCAs: p.pool})
	require.NoError(t, err)
	require.Equal(t, tls.RequireAndVerifyClientCert, srvCfg.ClientAuth)

	noCert, err := security.ClientConfig(security.ProfileTLSBasicAuth, security.ClientOptions{RootCAs: p.pool, CSMSHost: fqdn})
	require.NoError(t, err)
	_, _, srvErr := handshake(t, srvCfg, noCert)
	require.Error(t, srvErr, "no client certificate")

	station := p.issue(t, ecKey(t), "SERIAL-0001", x509.ExtKeyUsageClientAuth)
	withCert, err := security.ClientConfig(security.ProfileTLSClientCert, security.ClientOptions{RootCAs: p.pool, CSMSHost: fqdn, Certificate: &station})
	require.NoError(t, err)
	_, cliErr, srvErr := handshake(t, srvCfg, withCert)
	require.NoError(t, cliErr)
	require.NoError(t, srvErr)

	require.NoError(t, security.CheckStationCertificate(station.Leaf, "SERIAL-0001", "CSO"))
	require.Error(t, security.CheckStationCertificate(station.Leaf, "SERIAL-0002", "CSO"))
	require.Error(t, security.CheckStationCertificate(station.Leaf, "SERIAL-0001", "Other CSO"))
	require.NoError(t, security.CheckStationCertificate(station.Leaf, "SERIAL-0001", ""))

	_, err = security.ServerConfig(security.ProfileTLSClientCert, security.ServerOptions{Certificates: srvCfg.Certificates})
	require.Error(t, err, "profile 3 needs ClientCAs")
	_, err = security.ClientConfig(security.ProfileTLSClientCert, security.ClientOptions{CSMSHost: fqdn})
	require.Error(t, err, "profile 3 needs a station certificate")
}

func TestConfigs_RefuseProfile1AndWeakKeys(t *testing.T) {
	_, err := security.ServerConfig(security.ProfileBasicAuth, security.ServerOptions{})
	require.ErrorIs(t, err, security.ErrProfile)
	_, err = security.ClientConfig(security.ProfileBasicAuth, security.ClientOptions{CSMSHost: fqdn})
	require.ErrorIs(t, err, security.ErrProfile)

	p := newPKI(t)
	weak := p.issue(t, rsaKey(t, 1024), fqdn, x509.ExtKeyUsageServerAuth)
	_, err = security.ServerConfig(security.ProfileTLSBasicAuth, security.ServerOptions{Certificates: []tls.Certificate{weak}})
	require.ErrorContains(t, err, "A00.FR.502")
	_, err = security.ServerConfig(security.ProfileTLSBasicAuth, security.ServerOptions{Certificates: []tls.Certificate{weak}, SkipKeyCheck: true})
	require.NoError(t, err)
}
