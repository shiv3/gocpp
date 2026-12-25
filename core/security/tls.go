// Package security provides TLS building blocks for the OCPP security profiles
// (OCPP 2.0.1 Part 2 §A00, "Security profiles"; the OCPP 1.6 security
// whitepaper defines the same three profiles).
//
//   - Profile 1: HTTP Basic authentication, no TLS. Not offered here: it needs
//     no TLS configuration (and is meant for trusted networks only).
//   - Profile 2: TLS with Basic authentication. The CSMS authenticates with a
//     server certificate; the charging station with Basic auth.
//   - Profile 3: TLS with client certificates on both sides.
//
// Go's crypto/tls defaults differ from OCPP in two places that these helpers
// fix:
//
//   - Cipher suites: since Go 1.22 the TLS_RSA_* key-exchange suites are off
//     unless listed in Config.CipherSuites, but A00.FR.318 requires a CSMS to
//     support TLS_RSA_WITH_AES_128_GCM_SHA256 and TLS_RSA_WITH_AES_256_GCM_SHA384
//     and A00.FR.319 lets a charging station support only that pair.
//     CipherSuites lists them explicitly.
//   - Server name: crypto/x509 ignores the subject Common Name, but OCPP names
//     the CSMS by CN (A00.FR.309: the station "SHALL verify that the
//     commonName matches the CSMS's FQDN"; A00.FR.510: the CSMS certificate
//     carries the FQDN in CN). VerifyCSMSCertificate accepts a CN match and,
//     when the certificate has DNS subjectAltNames, a standard SAN match.
package security

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Profile is an OCPP security profile number.
type Profile int

// The OCPP security profiles (OCPP 2.0.1 Part 2 §A00.2).
const (
	// ProfileBasicAuth is profile 1: Basic auth over plain WebSocket. It has no
	// TLS configuration; ServerConfig and ClientConfig refuse it.
	ProfileBasicAuth Profile = 1
	// ProfileTLSBasicAuth is profile 2: TLS with a CSMS certificate, the
	// station authenticates with Basic auth.
	ProfileTLSBasicAuth Profile = 2
	// ProfileTLSClientCert is profile 3: TLS with client certificates.
	ProfileTLSClientCert Profile = 3
)

// ErrProfile is returned for a profile number the helpers do not configure.
var ErrProfile = errors.New("security: profile has no TLS configuration (want 2 or 3)")

// CipherSuites are the TLS 1.2 cipher suites the helpers enable: the four of
// A00.FR.318 (two ECDHE_ECDSA, two TLS_RSA) plus Go's other secure ECDHE AEAD
// suites. TLS 1.3 suites are not configurable in Go and are always on. None of
// them uses CBC, RC4, 3DES or SHA-1 MACs (A00.FR.320).
func CipherSuites() []uint16 {
	return []uint16{
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, // A00.FR.318
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384, // A00.FR.318
		tls.TLS_RSA_WITH_AES_128_GCM_SHA256,         // A00.FR.318
		tls.TLS_RSA_WITH_AES_256_GCM_SHA384,         // A00.FR.318
		tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
		tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
	}
}

// ServerOptions configures ServerConfig.
type ServerOptions struct {
	// Certificates are the CSMS certificates. A00.FR.318 notes that a CSMS needs
	// two (one RSA, one ECDSA) to serve both cipher suite families; crypto/tls
	// picks the one that matches the client's suites. At least one is required.
	Certificates []tls.Certificate
	// ClientCAs verifies charging station certificates (profile 3, A00.FR.403).
	// Required for profile 3, ignored for profile 2.
	ClientCAs *x509.CertPool
	// SkipKeyCheck turns off the key strength check of Certificates
	// (A00.FR.502/503: RSA at least 2048 bits, EC at least 224 bits).
	SkipKeyCheck bool
}

// ServerConfig returns the CSMS-side TLS configuration for profile 2 or 3:
// TLS 1.2 minimum (A00.FR.313), the CipherSuites list (A00.FR.318), and for
// profile 3 a required and verified client certificate (A00.FR.402/403). Use it
// as http.Server.TLSConfig in front of csms.Server.Handler. Checking that a
// station's certificate belongs to it (A00.FR.404/405) is
// CheckStationCertificate's job, in an authenticator.
func ServerConfig(p Profile, o ServerOptions) (*tls.Config, error) {
	if p != ProfileTLSBasicAuth && p != ProfileTLSClientCert {
		return nil, ErrProfile
	}
	if len(o.Certificates) == 0 {
		return nil, errors.New("security: ServerConfig needs at least one certificate")
	}
	if !o.SkipKeyCheck {
		for i := range o.Certificates {
			if err := checkTLSCertKey(&o.Certificates[i]); err != nil {
				return nil, err
			}
		}
	}
	certs := o.Certificates
	cfg := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		CipherSuites: CipherSuites(),
		Certificates: certs,
		// With several certificates crypto/tls picks the first one that suits
		// the ClientHello, including its server name, and the name check
		// ignores the Common Name an OCPP CSMS certificate uses: with SNI set,
		// an RSA-only station would get the ECDSA certificate and fail. Select
		// by key and cipher suite, preferring a certificate that also matches
		// the name.
		GetCertificate: func(chi *tls.ClientHelloInfo) (*tls.Certificate, error) {
			return selectCertificate(certs, chi), nil
		},
	}
	if p == ProfileTLSClientCert {
		if o.ClientCAs == nil {
			return nil, errors.New("security: profile 3 needs ClientCAs")
		}
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = o.ClientCAs
	}
	return cfg, nil
}

// ClientOptions configures ClientConfig.
type ClientOptions struct {
	// RootCAs verifies the CSMS certificate path (A00.FR.308). nil uses the
	// system roots.
	RootCAs *x509.CertPool
	// CSMSHost is the CSMS FQDN the certificate must name (A00.FR.309), usually
	// the host of the CSMS URL. Required.
	CSMSHost string
	// Certificate is the charging station certificate (profile 3, A00.FR.401/402).
	// Required for profile 3, ignored for profile 2.
	Certificate *tls.Certificate
}

// ClientConfig returns the charging-station-side TLS configuration for profile
// 2 or 3: TLS 1.2 minimum (A00.FR.313), the CipherSuites list (A00.FR.319), the
// CSMS certificate checked with VerifyCSMSCertificate (path and name,
// A00.FR.308/309; a failure ends the handshake, A00.FR.311), and for profile 3
// the station certificate. Pass it to cp.WithTLSConfig.
func ClientConfig(p Profile, o ClientOptions) (*tls.Config, error) {
	if p != ProfileTLSBasicAuth && p != ProfileTLSClientCert {
		return nil, ErrProfile
	}
	if o.CSMSHost == "" {
		return nil, errors.New("security: ClientConfig needs CSMSHost")
	}
	cfg := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		CipherSuites: CipherSuites(),
		ServerName:   o.CSMSHost,
		// Go's built-in verification ignores the Common Name, which OCPP uses to
		// name the CSMS; VerifyConnection does the full check instead.
		InsecureSkipVerify: true, //nolint:gosec // replaced by VerifyConnection below
		VerifyConnection:   VerifyCSMSCertificate(o.RootCAs, o.CSMSHost),
	}
	if p == ProfileTLSClientCert {
		if o.Certificate == nil {
			return nil, errors.New("security: profile 3 needs a station Certificate")
		}
		cfg.Certificates = []tls.Certificate{*o.Certificate}
	}
	return cfg, nil
}

// VerifyCSMSCertificate returns a tls.Config.VerifyConnection function that
// verifies the CSMS certificate path against roots (nil: system roots) for
// server authentication, and that the certificate names host: its subject
// Common Name equals host (A00.FR.309/A00.FR.510, case-insensitive, a trailing
// dot ignored), or it carries DNS subjectAltNames and one matches host by the
// usual rules (x509.Certificate.VerifyHostname). Use it with
// InsecureSkipVerify, which only turns off Go's built-in check.
func VerifyCSMSCertificate(roots *x509.CertPool, host string) func(tls.ConnectionState) error {
	return func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return errors.New("security: CSMS sent no certificate")
		}
		leaf := cs.PeerCertificates[0]
		inter := x509.NewCertPool()
		for _, c := range cs.PeerCertificates[1:] {
			inter.AddCert(c)
		}
		if _, err := leaf.Verify(x509.VerifyOptions{
			Roots:         roots,
			Intermediates: inter,
			CurrentTime:   time.Now(),
			KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); err != nil {
			return fmt.Errorf("security: CSMS certificate path: %w", err)
		}
		return CheckCSMSName(leaf, host)
	}
}

// CheckCSMSName reports whether cert names host: by subject Common Name
// (A00.FR.309) or, when present, by a DNS subjectAltName.
func CheckCSMSName(cert *x509.Certificate, host string) error {
	want := normHost(host)
	if want != "" && normHost(cert.Subject.CommonName) == want {
		return nil
	}
	if len(cert.DNSNames) > 0 || len(cert.IPAddresses) > 0 {
		if err := cert.VerifyHostname(host); err == nil {
			return nil
		}
	}
	return fmt.Errorf("security: CSMS certificate names %q, not %q", cert.Subject.CommonName, host)
}

func normHost(h string) string { return strings.ToLower(strings.TrimSuffix(h, ".")) }

// CheckStationCertificate checks the identity fields of a verified charging
// station certificate (profile 3): the subject O equals operator, the CSO name
// (A00.FR.404, skipped when operator is empty), and the subject CN equals
// serial, the station's serial number (A00.FR.405/A00.FR.511). The CSMS keeps
// the mapping from station identity to serial number.
func CheckStationCertificate(cert *x509.Certificate, serial, operator string) error {
	if cert == nil {
		return errors.New("security: no station certificate")
	}
	if cert.Subject.CommonName != serial {
		return fmt.Errorf("security: station certificate CN %q, want serial %q", cert.Subject.CommonName, serial)
	}
	if operator != "" {
		for _, o := range cert.Subject.Organization {
			if o == operator {
				return nil
			}
		}
		return fmt.Errorf("security: station certificate O %q, want %q", cert.Subject.Organization, operator)
	}
	return nil
}

// CheckKeyStrength applies A00.FR.502/503 to a certificate's public key: RSA at
// least 2048 bits, elliptic curve at least 224 bits. Ed25519 passes.
func CheckKeyStrength(cert *x509.Certificate) error {
	switch k := cert.PublicKey.(type) {
	case *rsa.PublicKey:
		if k.N.BitLen() < 2048 {
			return fmt.Errorf("security: RSA key of %d bits, at least 2048 required (A00.FR.502)", k.N.BitLen())
		}
	case *ecdsa.PublicKey:
		if k.Curve.Params().BitSize < 224 {
			return fmt.Errorf("security: EC key of %d bits, at least 224 required (A00.FR.503)", k.Curve.Params().BitSize)
		}
	case ed25519.PublicKey:
	default:
		return fmt.Errorf("security: unsupported public key type %T", cert.PublicKey)
	}
	return nil
}

func checkTLSCertKey(c *tls.Certificate) error {
	leaf := c.Leaf
	if leaf == nil {
		if len(c.Certificate) == 0 {
			return errors.New("security: certificate without data")
		}
		var err error
		if leaf, err = x509.ParseCertificate(c.Certificate[0]); err != nil {
			return fmt.Errorf("security: parse certificate: %w", err)
		}
	}
	return CheckKeyStrength(leaf)
}

// selectCertificate picks the certificate for chi: the first that crypto/tls
// accepts for the hello, then the first that suits it apart from the server
// name, else the first one.
func selectCertificate(certs []tls.Certificate, chi *tls.ClientHelloInfo) *tls.Certificate {
	for i := range certs {
		if chi.SupportsCertificate(&certs[i]) == nil {
			return &certs[i]
		}
	}
	if chi.ServerName != "" {
		anon := *chi
		anon.ServerName = ""
		for i := range certs {
			if anon.SupportsCertificate(&certs[i]) == nil {
				return &certs[i]
			}
		}
	}
	return &certs[0]
}
