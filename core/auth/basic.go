package auth

import "net/http"

// VerifyBasic checks the parsed charge point id and password, returning the identity.
type VerifyBasic func(cpID, password string) (Identity, error)

type basicAuth struct {
	verify    VerifyBasic
	matchUser bool
}

// BasicAuth authenticates using HTTP Basic credentials (OCPP Security Profile 1/2).
// The verifier receives the charge point id parsed from the request path. If
// the returned identity leaves Credential empty, it is set to the HTTP Basic
// username.
//
// The username itself is not checked: any username with the right password
// for the path's charge point id is accepted. Use BasicAuthStrict for the
// check the OCPP specifications require of a CSMS.
func BasicAuth(verify VerifyBasic) Authenticator { return basicAuth{verify: verify} }

// BasicAuthStrict is BasicAuth that also requires the HTTP Basic username to
// equal the charge point id parsed from the request path: "The username SHALL
// be equal to the Charging Station identity" (OCPP 2.0.1 and 2.1 Part 2
// A00.FR.204 and A00.FR.303; OCPP-J 1.6 §6.2.2), and the CSMS validates both
// username and password (A00.FR.207, A00.FR.324). A different username is
// refused with ErrUnauthorized before the verifier runs.
func BasicAuthStrict(verify VerifyBasic) Authenticator {
	return basicAuth{verify: verify, matchUser: true}
}

func (b basicAuth) Authenticate(r *http.Request, cpID string) (Identity, error) {
	user, pass, ok := r.BasicAuth()
	if !ok {
		return Identity{}, ErrUnauthorized
	}
	if cpID == "" {
		cpID = user
	}
	if b.matchUser && user != cpID {
		return Identity{}, ErrUnauthorized
	}
	id, err := b.verify(cpID, pass)
	if err != nil {
		return Identity{}, err
	}
	if id.Method == "" {
		id.Method = AuthMethodBasic
	}
	if id.CPID == "" {
		id.CPID = cpID
	}
	if id.Credential == "" {
		id.Credential = user
	}
	return id, nil
}
