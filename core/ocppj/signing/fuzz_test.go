package signing

import (
	"bytes"
	"testing"

	"github.com/shiv3/gocpp/core/ocppj"
)

// FuzzVerifyPayload feeds arbitrary bytes, seeded with a genuine signed payload,
// to the JWS parsers. Neither may panic; whatever VerifyPayload accepts must be
// a well-formed JWS whose unverified payload is the verified one and whose
// header matches the expectations it was checked against.
func FuzzVerifyPayload(f *testing.F) {
	key, cert := testECDSACert(f)
	s, err := NewSigner(key, cert)
	if err != nil {
		f.Fatal(err)
	}
	signed, err := s.SignPayload("BootNotification", ocppj.Call, []byte(`{"reason":"PowerUp"}`))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(signed)
	f.Add([]byte(`{"protected":"","payload":"","signature":""}`))
	f.Add([]byte(`{"protected":"e30","payload":"e30","signatures":[{"signature":""}]}`))
	f.Add([]byte(`a.b.c`))
	v := NewVerifier(cert)
	f.Fuzz(func(t *testing.T, raw []byte) {
		unverified, uerr := UnwrapPayload(raw)
		payload, hdr, err := v.VerifyPayload(raw, "BootNotification", ocppj.Call)
		if err != nil {
			return
		}
		if uerr != nil {
			t.Fatalf("VerifyPayload accepts %q but UnwrapPayload rejects it: %v", raw, uerr)
		}
		if !bytes.Equal(unverified, payload) {
			t.Fatalf("verified payload %q differs from unverified %q", payload, unverified)
		}
		if hdr.OCPPAction != "BootNotification" || hdr.OCPPMessageTypeID != int(ocppj.Call) || hdr.Alg != "ES256" {
			t.Fatalf("accepted header %+v", hdr)
		}
	})
}
