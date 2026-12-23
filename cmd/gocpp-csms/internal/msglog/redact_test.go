package msglog

import (
	"strings"
	"testing"

	"github.com/shiv3/gocpp/core/observability"
	"github.com/shiv3/gocpp/core/ocppj"
)

// TestRedactSecrets covers every credential the three OCPP versions carry in a
// message: each frame holds the secret "s3cr3t-value" and none of the logged
// payloads may contain it.
func TestRedactSecrets(t *testing.T) {
	const secret = "s3cr3t-value"
	type fr struct {
		dir observability.FrameDirection
		raw string
	}
	out, in := observability.FrameOut, observability.FrameIn
	cases := []struct {
		name   string
		v      ocppj.Version
		frames []fr
		keep   []string // substrings that must survive (non-secret fields)
	}{
		{"1.6 ChangeConfiguration AuthorizationKey", ocppj.V16, []fr{{out, `[2,"1","ChangeConfiguration",{"key":"AuthorizationKey","value":"` + secret + `"}]`}}, []string{"AuthorizationKey"}},
		{"1.6 GetConfiguration result AuthorizationKey", ocppj.V16, []fr{
			{out, `[2,"1","GetConfiguration",{}]`},
			{in, `[3,"1",{"configurationKey":[{"key":"HeartbeatInterval","readonly":false,"value":"300"},{"key":"AuthorizationKey","readonly":false,"value":"` + secret + `"}]}]`},
		}, []string{`"300"`, "AuthorizationKey"}},
		{"2.0.1 SetVariables BasicAuthPassword", ocppj.V201, []fr{{out, `[2,"1","SetVariables",{"setVariableData":[{"component":{"name":"SecurityCtrlr"},"variable":{"name":"BasicAuthPassword"},"attributeValue":"` + secret + `"}]}]`}}, nil},
		{"2.1 SetVariables NetworkConfiguration secrets", ocppj.V21, []fr{{out, `[2,"1","SetVariables",{"setVariableData":[` +
			`{"component":{"name":"NetworkConfiguration","instance":"1"},"variable":{"name":"VpnPassword"},"attributeValue":"` + secret + `"},` +
			`{"component":{"name":"NetworkConfiguration","instance":"1"},"variable":{"name":"VpnKey"},"attributeValue":"` + secret + `"},` +
			`{"component":{"name":"NetworkConfiguration","instance":"1"},"variable":{"name":"ApnPassword"},"attributeValue":"` + secret + `"},` +
			`{"component":{"name":"NetworkConfiguration","instance":"1"},"variable":{"name":"SimPin"},"attributeValue":"` + secret + `"},` +
			`{"component":{"name":"NetworkConfiguration","instance":"1"},"variable":{"name":"BasicAuthPassword"},"attributeValue":"` + secret + `"},` +
			`{"component":{"name":"NetworkConfiguration","instance":"1"},"variable":{"name":"VpnUser"},"attributeValue":"alice"}]}]`}}, []string{"alice"}},
		{"2.0.1 SetNetworkProfile vpn and apn", ocppj.V201, []fr{{out, `[2,"1","SetNetworkProfile",{"configurationSlot":1,"connectionData":{"ocppVersion":"OCPP20","ocppTransport":"JSON","ocppCsmsUrl":"wss://x/","messageTimeout":30,"securityProfile":1,"ocppInterface":"Wired0",` +
			`"vpn":{"server":"vpn.example","user":"alice","password":"` + secret + `","key":"` + secret + `","type":"IPSec"},` +
			`"apn":{"apn":"internet","apnUserName":"bob","apnPassword":"` + secret + `","simPin":1234,"apnAuthentication":"AUTO"}}}]`}}, []string{"vpn.example", "alice", "bob"}},
		{"2.1 SetNetworkProfile basicAuthPassword", ocppj.V21, []fr{{out, `[2,"1","SetNetworkProfile",{"configurationSlot":1,"connectionData":{"ocppTransport":"JSON","ocppCsmsUrl":"wss://x/","messageTimeout":30,"securityProfile":1,"ocppInterface":"Wired0","identity":"CP1","basicAuthPassword":"` + secret + `"}}]`}}, []string{"CP1"}},
		{"2.x GetVariables result BasicAuthPassword", ocppj.V201, []fr{
			{out, `[2,"1","GetVariables",{"getVariableData":[{"component":{"name":"SecurityCtrlr"},"variable":{"name":"BasicAuthPassword"}}]}]`},
			{in, `[3,"1",{"getVariableResult":[{"attributeStatus":"Accepted","component":{"name":"SecurityCtrlr"},"variable":{"name":"BasicAuthPassword"},"attributeValue":"` + secret + `"}]}]`},
		}, nil},
		{"2.x NotifyReport BasicAuthPassword", ocppj.V201, []fr{{in, `[2,"1","NotifyReport",{"requestId":1,"generatedAt":"2026-01-01T00:00:00Z","seqNo":0,"reportData":[{"component":{"name":"SecurityCtrlr"},"variable":{"name":"BasicAuthPassword"},"variableAttribute":[{"value":"` + secret + `","mutability":"WriteOnly"}]},{"component":{"name":"OCPPCommCtrlr"},"variable":{"name":"HeartbeatInterval"},"variableAttribute":[{"value":"300"}]}]}]`}}, []string{`"300"`}},
		{"2.1 signed SetNetworkProfile", ocppj.V21, []fr{{out, `[2,"1","SetNetworkProfile-Signed",{"payload":"eyJjb25uZWN0aW9uRGF0YSI6eyJiYXNpY0F1dGhQYXNzd29yZCI6InMzY3IzdC12YWx1ZSJ9fQ","signatures":[{"protected":"e30","signature":"AA"}],"plain":"` + secret + `"}]`}}, nil},
		{"2.1 signed SetVariables", ocppj.V21, []fr{{out, `[2,"1","SetVariables-Signed",{"payload":"eyJ9","signatures":[],"x":"` + secret + `"}]`}}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ring := NewRing(10)
			l := New(ring.Add)
			for _, f := range c.frames {
				l.Observe(observability.FrameEvent{CPID: "CP1", Version: c.v, Direction: f.dir, Raw: []byte(f.raw)})
			}
			var all strings.Builder
			for _, e := range ring.Query(Filter{}, 0) {
				all.Write(e.Payload)
				all.WriteString(e.Raw)
			}
			s := all.String()
			if strings.Contains(s, secret) || strings.Contains(s, "eyJjb25uZWN0aW9uRGF0YSI6") {
				t.Fatalf("secret logged: %s", s)
			}
			if !strings.Contains(s, Redacted) {
				t.Fatalf("no redaction marker: %s", s)
			}
			for _, k := range c.keep {
				if !strings.Contains(s, k) {
					t.Fatalf("lost %q: %s", k, s)
				}
			}
		})
	}
}
