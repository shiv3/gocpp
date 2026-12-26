package octrace

import (
	"bytes"
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var t0 = time.Date(2026, 7, 14, 2, 0, 0, 123_000_000, time.UTC)

func frame(dir Direction, raw string) Frame {
	return Frame{Time: t0, StationID: "CP001", Version: "ocpp1.6", Direction: dir, Raw: []byte(raw)}
}

func lines(b *bytes.Buffer) []string {
	return strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
}

func TestGoldenRecords(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	for _, f := range []Frame{
		frame(CPToCSMS, `[2,"abc-1","BootNotification",{"chargePointVendor":"Example","chargePointModel":"Sim"}]`),
		frame(CSMSToCP, `[3,"abc-1",{"status":"Accepted","interval":300}]`),
		frame(CPToCSMS, `[2,"abc-2","StatusNotification",{"connectorId": 2,"status":"Available"}]`),
		frame(CSMSToCP, `[4,"abc-2","NotSupported","no such thing",{"hint":1}]`),
		frame(CSMSToCP, `[2,"srv-1","Reset",{"type":"Soft"}]`),
		frame(CPToCSMS, `[3,"srv-1",{"status":"Accepted"}]`),
	} {
		require.NoError(t, w.Record(f))
	}
	want := []string{
		`{"schemaVersion":"1.1","timestamp":"2026-07-14T02:00:00.123Z","ocppVersion":"1.6","transport":"json","chargePointId":"CP001","direction":"cp-to-csms","messageType":"CALL","messageId":"abc-1","action":"BootNotification","payload":{"chargePointVendor":"Example","chargePointModel":"Sim"},"raw":"[2,\"abc-1\",\"BootNotification\",{\"chargePointVendor\":\"Example\",\"chargePointModel\":\"Sim\"}]"}`,
		`{"schemaVersion":"1.1","timestamp":"2026-07-14T02:00:00.123Z","ocppVersion":"1.6","transport":"json","chargePointId":"CP001","direction":"csms-to-cp","messageType":"CALLRESULT","messageId":"abc-1","action":"BootNotification","payload":{"status":"Accepted","interval":300},"raw":"[3,\"abc-1\",{\"status\":\"Accepted\",\"interval\":300}]"}`,
		`{"schemaVersion":"1.1","timestamp":"2026-07-14T02:00:00.123Z","ocppVersion":"1.6","transport":"json","chargePointId":"CP001","connectorId":2,"direction":"cp-to-csms","messageType":"CALL","messageId":"abc-2","action":"StatusNotification","payload":{"connectorId":2,"status":"Available"},"raw":"[2,\"abc-2\",\"StatusNotification\",{\"connectorId\": 2,\"status\":\"Available\"}]"}`,
		`{"schemaVersion":"1.1","timestamp":"2026-07-14T02:00:00.123Z","ocppVersion":"1.6","transport":"json","chargePointId":"CP001","connectorId":2,"direction":"csms-to-cp","messageType":"CALLERROR","messageId":"abc-2","action":"StatusNotification","raw":"[4,\"abc-2\",\"NotSupported\",\"no such thing\",{\"hint\":1}]","error":{"code":"NotSupported","description":"no such thing","details":{"hint":1}}}`,
		`{"schemaVersion":"1.1","timestamp":"2026-07-14T02:00:00.123Z","ocppVersion":"1.6","transport":"json","chargePointId":"CP001","direction":"csms-to-cp","messageType":"CALL","messageId":"srv-1","action":"Reset","payload":{"type":"Soft"},"raw":"[2,\"srv-1\",\"Reset\",{\"type\":\"Soft\"}]"}`,
		`{"schemaVersion":"1.1","timestamp":"2026-07-14T02:00:00.123Z","ocppVersion":"1.6","transport":"json","chargePointId":"CP001","direction":"cp-to-csms","messageType":"CALLRESULT","messageId":"srv-1","action":"Reset","payload":{"status":"Accepted"},"raw":"[3,\"srv-1\",{\"status\":\"Accepted\"}]"}`,
	}
	require.Equal(t, want, lines(&buf))
}

func TestMalformedFramesAreKept(t *testing.T) {
	cases := []struct {
		name, raw string
		check     func(t *testing.T, r Record)
	}{
		{"not json", `hello`, func(t *testing.T, r Record) {
			require.Empty(t, r.MessageType)
			require.Empty(t, r.MessageID)
			require.Contains(t, r.Meta["malformed"], "not an OCPP-J array")
		}},
		{"not an array", `{"a":1}`, func(t *testing.T, r Record) { require.Empty(t, r.MessageType) }},
		{"truncated json", `[2,"x","Heartbeat",{`, func(t *testing.T, r Record) { require.Empty(t, r.MessageType) }},
		{"short call", `[2,"x"]`, func(t *testing.T, r Record) {
			require.Equal(t, "CALL", r.MessageType)
			require.Equal(t, "x", r.MessageID)
			require.Empty(t, r.Action)
			require.Contains(t, r.Meta["malformed"], "element count")
		}},
		{"numeric action", `[2,"x",5,{}]`, func(t *testing.T, r Record) {
			require.Equal(t, "CALL", r.MessageType)
			require.Empty(t, r.Action)
			require.Equal(t, "action is not a string", r.Meta["malformed"])
		}},
		{"unknown type 6 (SEND)", `[6,"x","Notify",{}]`, func(t *testing.T, r Record) {
			require.Empty(t, r.MessageType)
			require.Equal(t, "x", r.MessageID)
			require.EqualValues(t, 6, r.Meta["messageTypeId"])
		}},
		{"callerror without error object", `[4,"x"]`, func(t *testing.T, r Record) {
			require.Equal(t, "CALLERROR", r.MessageType)
			require.NotNil(t, r.Error)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			w := NewWriter(&buf)
			require.NoError(t, w.Record(frame(CPToCSMS, c.raw)))
			recs := decodeAll(t, &buf)
			require.Len(t, recs, 1)
			require.Equal(t, c.raw, recs[0].Raw, "raw is kept verbatim")
			require.Equal(t, CPToCSMS, recs[0].Direction)
			c.check(t, recs[0])
		})
	}
}

func TestInvalidUTF8KeepsExactBytes(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	require.NoError(t, w.Record(Frame{Time: t0, StationID: "CP", Direction: CPToCSMS, Raw: []byte("[2,\"x\",\"A\xff\",{}]")}))
	r := decodeAll(t, &buf)[0]
	require.Equal(t, base64.StdEncoding.EncodeToString([]byte("[2,\"x\",\"A\xff\",{}]")), r.Meta["rawBase64"])
	require.Contains(t, r.Raw, "A\uFFFD")
}

func TestBinaryAndWriteErrorMeta(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	require.NoError(t, w.Record(Frame{Time: t0, StationID: "CP", Direction: CPToCSMS, Raw: []byte{0, 1, 2}, Binary: true}))
	f := frame(CSMSToCP, `[2,"s","Reset",{}]`)
	f.WriteError = "broken pipe"
	require.NoError(t, w.Record(f))
	recs := decodeAll(t, &buf)
	require.Equal(t, true, recs[0].Meta["binary"])
	require.Equal(t, "broken pipe", recs[1].Meta["writeError"])
	require.Equal(t, "CALL", recs[1].MessageType)
}

func TestCorrelationIsPerStationAndDirection(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	a := func(st string, d Direction, raw string) Frame {
		return Frame{Time: t0, StationID: st, Direction: d, Raw: []byte(raw)}
	}
	// Same message id on two stations, and the same id used by both peers.
	require.NoError(t, w.Record(a("A", CPToCSMS, `[2,"1","Heartbeat",{}]`)))
	require.NoError(t, w.Record(a("B", CPToCSMS, `[2,"1","Authorize",{"idTag":"x"}]`)))
	require.NoError(t, w.Record(a("A", CSMSToCP, `[2,"1","Reset",{"type":"Hard"}]`)))
	require.NoError(t, w.Record(a("B", CSMSToCP, `[3,"1",{}]`)))
	require.NoError(t, w.Record(a("A", CPToCSMS, `[3,"1",{}]`)))
	require.NoError(t, w.Record(a("A", CSMSToCP, `[3,"1",{}]`)))
	recs := decodeAll(t, &buf)
	require.Equal(t, "Authorize", recs[3].Action)
	require.Equal(t, "Reset", recs[4].Action)
	require.Equal(t, "Heartbeat", recs[5].Action)
	// An answered call is forgotten: a second result has no action.
	require.NoError(t, w.Record(a("A", CSMSToCP, `[3,"1",{}]`)))
	require.Empty(t, decodeAll(t, &buf)[6].Action)
}

func TestCorrelationMemoryIsBounded(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf, WithMaxPending(3))
	for _, id := range []string{"1", "2", "3", "4", "5"} {
		require.NoError(t, w.Record(frame(CPToCSMS, `[2,"`+id+`","Heartbeat",{}]`)))
	}
	require.LessOrEqual(t, len(w.pending), 3)
	require.NoError(t, w.Record(frame(CSMSToCP, `[3,"1",{}]`))) // evicted
	require.NoError(t, w.Record(frame(CSMSToCP, `[3,"5",{}]`))) // kept
	recs := decodeAll(t, &buf)
	require.Empty(t, recs[5].Action)
	require.Equal(t, "Heartbeat", recs[6].Action)
	require.Equal(t, "CALLRESULT", recs[5].MessageType, "an uncorrelated result is still recorded")
}

func TestConnectorIDFrom2x(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	f := frame(CPToCSMS, `[2,"t","TransactionEvent",{"eventType":"Started","evse":{"id":1,"connectorId":3}}]`)
	f.Version = "2.0.1"
	require.NoError(t, w.Record(f))
	r := decodeAll(t, &buf)[0]
	require.NotNil(t, r.ConnectorID)
	require.Equal(t, 3, *r.ConnectorID)
	require.Equal(t, "2.0.1", r.OCPPVersion)
}

func TestNormalizeVersion(t *testing.T) {
	for in, want := range map[string]string{"ocpp1.6": "1.6", "1.6": "1.6", "ocpp2.0.1": "2.0.1", "ocpp2.1": "2.1", "": "", "ocpp9": "", "foo": ""} {
		require.Equal(t, want, NormalizeVersion(in), in)
	}
}

func TestConcurrentRecordKeepsLinesWhole(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&lockedWriter{w: &buf})
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				_ = w.Record(frame(CPToCSMS, `[2,"c","Heartbeat",{}]`))
			}
		}()
	}
	wg.Wait()
	require.Len(t, decodeAll(t, &buf), 800)
}

type lockedWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func BenchmarkRecord(b *testing.B) {
	w := NewWriter(discard{})
	call := frame(CPToCSMS, `[2,"abc-1","MeterValues",{"connectorId":1,"transactionId":7,"meterValue":[{"timestamp":"2026-07-14T02:00:00Z","sampledValue":[{"value":"1234","unit":"Wh"}]}]}]`)
	res := frame(CSMSToCP, `[3,"abc-1",{}]`)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = w.Record(call)
		_ = w.Record(res)
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }
