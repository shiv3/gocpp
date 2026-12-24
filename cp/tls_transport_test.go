package cp

import (
	"crypto/tls"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// With WithTLSConfig the dial uses the same transport settings as without it
// (http.DefaultTransport: proxy from the environment, dial and TLS handshake
// timeouts), only with the given TLS configuration. A bare http.Transport has
// no handshake timeout, so a server that accepts TCP and never answers the TLS
// handshake would block Run for ever.
func TestTLSConfigKeepsDefaultTransportSettings(t *testing.T) {
	tlsCfg := &tls.Config{ServerName: "csms.example", MinVersion: tls.VersionTLS12}
	cfg := defaultClientConfig()
	WithTLSConfig(tlsCfg).apply(&cfg)

	tr, ok := cfg.dialOptions().HTTPClient.Transport.(*http.Transport)
	require.True(t, ok)
	def := http.DefaultTransport.(*http.Transport)
	require.Same(t, tlsCfg, tr.TLSClientConfig)
	require.NotNil(t, tr.Proxy, "proxy from the environment")
	require.NotNil(t, tr.DialContext, "dialer with a timeout")
	require.Equal(t, def.TLSHandshakeTimeout, tr.TLSHandshakeTimeout)
	require.Positive(t, tr.TLSHandshakeTimeout)
	require.NotSame(t, def, tr, "the default transport itself is not modified")
}
