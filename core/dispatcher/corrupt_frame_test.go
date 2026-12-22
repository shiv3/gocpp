package dispatcher

import (
	"strings"
	"testing"

	"github.com/shiv3/gocpp/core/ocppj"
	"github.com/stretchr/testify/require"
)

// corruptWant is the expected answer to a corrupt frame: no reply when code is empty.
type corruptWant struct{ code, id string }

func TestConn_CorruptFrameAnswer(t *testing.T) {
	long := strings.Repeat("x", 37)
	for _, tc := range []struct {
		name  string
		frame string
		v16   corruptWant
		v201  corruptWant
	}{
		{"truncated call with id", `[2,"rpc-malformed-1","Heartbeat",{`,
			corruptWant{"FormationViolation", "rpc-malformed-1"}, corruptWant{"FormatViolation", "rpc-malformed-1"}},
		{"truncated call, whitespace in prefix", " [ 2 , \"w1\" ,",
			corruptWant{"FormationViolation", "w1"}, corruptWant{"FormatViolation", "w1"}},
		{"truncated call, id only", `[2,"id-only"`,
			corruptWant{"FormationViolation", "id-only"}, corruptWant{"FormatViolation", "id-only"}},
		{"garbage", `not json at all`, corruptWant{}, corruptWant{"RpcFrameworkError", "-1"}},
		{"empty-ish", `[`, corruptWant{}, corruptWant{"RpcFrameworkError", "-1"}},
		{"call without readable id", `[2,`, corruptWant{}, corruptWant{"RpcFrameworkError", "-1"}},
		{"call with unterminated id", `[2,"abc`, corruptWant{}, corruptWant{"RpcFrameworkError", "-1"}},
		{"truncated call result", `[3,"r1",{"currentTime":`, corruptWant{}, corruptWant{}},
		{"truncated call error", `[4,"r2","InternalError","x`, corruptWant{}, corruptWant{}},
		{"truncated call result error", `[5,"r3","InternalError"`, corruptWant{}, corruptWant{}},
		{"truncated send", `[6,"r4","Action",{`, corruptWant{}, corruptWant{}},
		{"over-long id not echoed", `[2,"` + long + `","Heartbeat",{`, corruptWant{}, corruptWant{"RpcFrameworkError", "-1"}},
		{"empty id not echoed", `[2,"","Heartbeat",{`, corruptWant{}, corruptWant{"RpcFrameworkError", "-1"}},
		{"escaped id not salvaged", `[2,"a\"b","Heartbeat",{`, corruptWant{}, corruptWant{"RpcFrameworkError", "-1"}},
		{"non-call type with id", `[7,"id7","Heartbeat",{`, corruptWant{}, corruptWant{"RpcFrameworkError", "-1"}},
	} {
		for _, v := range []struct {
			sub  string
			want corruptWant
		}{{"ocpp1.6", tc.v16}, {"ocpp2.0.1", tc.v201}, {"ocpp2.1", tc.v201}} {
			t.Run(tc.name+"/"+v.sub, func(t *testing.T) {
				f := echoRig(t, v.sub, nil)
				f.Inject([]byte(tc.frame))
				if v.want.code != "" {
					arr := recvArr(t, f)
					require.Equal(t, []any{float64(4), v.want.id, v.want.code}, arr[:3])
					desc, _ := arr[3].(string)
					require.Equal(t, corruptFrameDescription, desc)
					require.NotContains(t, desc, "Heartbeat")
				} else {
					requireSilent(t, f)
				}
				// The connection stays open and serves the next frame.
				f.Inject([]byte(`[2,"hb","Heartbeat",{}]`))
				require.Equal(t, []any{float64(3), "hb"}, recvArr(t, f)[:2])
			})
		}
	}
}

func TestConn_CorruptFrameErrorCodeMapper(t *testing.T) {
	t.Run("mapper can suppress the corrupt-frame source", func(t *testing.T) {
		f := echoRig(t, "ocpp2.0.1", func(c *Config) {
			c.ErrorCodeMapper = func(ctx ErrorContext) (string, bool) {
				if ctx.Source == ErrorSourceCorruptFrame {
					require.Equal(t, "RpcFrameworkError", ctx.WireCode)
					return "", false
				}
				return ctx.WireCode, ctx.Reply
			}
		})
		f.Inject([]byte(`garbage`))
		requireSilent(t, f)
	})
	t.Run("mapper can change the code", func(t *testing.T) {
		f := echoRig(t, "ocpp1.6", func(c *Config) {
			c.ErrorCodeMapper = func(ctx ErrorContext) (string, bool) {
				if ctx.Source == ErrorSourceCorruptFrame {
					require.False(t, ctx.Reply)
					return "GenericError", true
				}
				return ctx.WireCode, ctx.Reply
			}
		})
		f.Inject([]byte(`garbage`))
		require.Equal(t, []any{float64(4), "-1", "GenericError"}, recvArr(t, f)[:3])
	})
	t.Run("salvaged id goes through the malformed-frame source", func(t *testing.T) {
		var got ErrorSource
		f := echoRig(t, "ocpp2.0.1", func(c *Config) {
			c.ErrorCodeMapper = func(ctx ErrorContext) (string, bool) {
				got = ctx.Source
				var pe *ocppj.ProtocolError
				require.ErrorAs(t, ctx.Err, &pe)
				require.Equal(t, "parse", pe.Stage)
				return ctx.WireCode, ctx.Reply
			}
		})
		f.Inject([]byte(`[2,"m1","Heartbeat",{`))
		recvArr(t, f)
		require.Equal(t, ErrorSourceMalformedFrame, got)
	})
	t.Run("ocpp-go mapper answers nothing", func(t *testing.T) {
		for _, sub := range []string{"ocpp1.6", "ocpp2.0.1"} {
			f := echoRig(t, sub, func(c *Config) { c.ErrorCodeMapper = OCPPGoErrorCodeMapper() })
			f.Inject([]byte(`[2,"m1","Heartbeat",{`))
			f.Inject([]byte(`garbage`))
			requireSilent(t, f)
			f.Inject([]byte(`[2,"hb","Heartbeat",{}]`))
			require.Equal(t, "hb", recvArr(t, f)[1])
		}
	})
}

func TestScanCorruptPrefix(t *testing.T) {
	p := scanCorruptPrefix([]byte("\t[ 2 ,\n\"idé\""))
	require.Equal(t, corruptPrefix{msgType: 2, typeKnown: true, msgID: "idé", idKnown: true}, p)
	require.False(t, scanCorruptPrefix([]byte("[2,\"a\x00b\"")).idKnown)
	require.False(t, scanCorruptPrefix([]byte("[2,\"a\xffb\"")).idKnown)
	require.False(t, scanCorruptPrefix([]byte(`[2.5,"a"`)).typeKnown)
}
