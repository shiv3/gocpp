package auth

import (
	"errors"
	"net/http"
)

// ErrUnknownStation refuses a charge point whose identity the CSMS does not
// know. The server answers the upgrade with HTTP 404, as OCPP-J 1.6 §3.2 and
// OCPP 2.0.1 Part 4 §3.2 recommend ("If the CSMS does not recognize the
// Charging Station identifier in the URL path, it SHOULD send an HTTP response
// with status 404"). Return it, or an error wrapping it, from an Authenticator
// or a VerifyBasic/VerifyMTLS function.
var ErrUnknownStation = errors.New("auth: unknown charge point")

// ErrForbidden refuses an authenticated charge point that may not connect (for
// example with the wrong security profile, OCPP 2.0.1 Part 2 A00.FR.002). The
// server answers HTTP 403.
var ErrForbidden = errors.New("auth: forbidden")

// HTTPStatus is the upgrade status for an authentication error:
// 404 for ErrUnknownStation, 403 for ErrForbidden, 401 otherwise.
func HTTPStatus(err error) int {
	switch {
	case errors.Is(err, ErrUnknownStation):
		return http.StatusNotFound
	case errors.Is(err, ErrForbidden):
		return http.StatusForbidden
	default:
		return http.StatusUnauthorized
	}
}

// Challenger is implemented by authenticators that ask for credentials. Its
// value is sent as the WWW-Authenticate header of a 401 answer, which RFC 7235
// §3.1 requires and which HTTP clients without preemptive Basic auth need
// before they send credentials (OCPP 2.0.1 Part 2 §A00, security profile 1:
// "HTTP/401 Authorization Required", then the request with credentials).
type Challenger interface {
	Challenge() string
}

// Challenge implements Challenger for BasicAuth.
func (basicAuth) Challenge() string { return `Basic realm="OCPP", charset="UTF-8"` }
