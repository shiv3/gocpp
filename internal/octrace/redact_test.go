package octrace

import (
	"bytes"
	"context"
	"testing"

	"github.com/shiv3/gocpp/core/observability"
	"github.com/stretchr/testify/require"
)

func TestRedactIDTags16(t *testing.T) {
	r := NewRedactor()
	got := string(r.Frame([]byte(`[2, "1","StartTransaction",{"connectorId":1,"idTag":"RFID-SECRET","meterStart":0}]`)))
	require.Equal(t, `[2,"1","StartTransaction",{"connectorId":1,"idTag":"TOKEN-0001","meterStart":0}]`, got)

	// Same token, same pseudonym; another token, another one; nested + lists.
	got = string(r.Frame([]byte(`[3,"1",{"idTagInfo":{"status":"Accepted","parentIdTag":"GROUP-A"}, "x":[{"idTag":"RFID-SECRET"},{"idTag":"OTHER"}]}]`)))
	require.Equal(t, `[3,"1",{"idTagInfo":{"status":"Accepted","parentIdTag":"TOKEN-0002"},"x":[{"idTag":"TOKEN-0001"},{"idTag":"TOKEN-0003"}]}]`, got)
}

func TestRedactIDToken2x(t *testing.T) {
	r := NewRedactor()
	got := string(r.Frame([]byte(`[2,"7","Authorize",{"idToken":{"idToken":"04A1B2","type":"ISO14443","additionalInfo":[{"additionalIdToken":"VID-1","type":"x"}]}}]`)))
	require.Equal(t, `[2,"7","Authorize",{"idToken":{"idToken":"TOKEN-0001","type":"ISO14443","additionalInfo":[{"additionalIdToken":"TOKEN-0002","type":"x"}]}}]`, got)
	got = string(r.Frame([]byte(`[3,"7",{"idTokenInfo":{"status":"Accepted","groupIdToken":{"idToken":"04A1B2","type":"Central"}}}]`)))
	require.Contains(t, got, `"groupIdToken":{"idToken":"TOKEN-0001"`)
}

func TestRedactLeavesOtherFramesAlone(t *testing.T) {
	r := NewRedactor()
	for _, raw := range []string{
		`[2,"idTag","Heartbeat",{}]`, // ids and actions are not tokens
		`[3,"1",{"currentTime":"2026-01-01T00:00:00Z"}]`,
		`[4,"1","InternalError","idTag",{}]`,
		`[2,"1","Foo",{"idToken":"not-an-object-in-1.6"}]`, // only idToken.idToken is a token
	} {
		require.Equal(t, raw, string(r.Frame([]byte(raw))))
	}
}

func TestRedactMalformedFrameReplacesKnownTokens(t *testing.T) {
	r := NewRedactor()
	r.Frame([]byte(`[2,"1","Authorize",{"idTag":"RFID-SECRET"}]`))
	got := string(r.Frame([]byte(`[2,"2","Authorize",{"idTag":"RFID-SECRET"`))) // truncated
	require.Equal(t, `[2,"2","Authorize",{"idTag":"TOKEN-0001"`, got)
}

func TestWriterRedactsPayloadAndRaw(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf, WithRedactor(NewRedactor()))
	require.NoError(t, w.Record(frame(CPToCSMS, `[2,"1","Authorize",{"idTag":"RFID-SECRET"}]`)))
	require.NoError(t, w.Record(frame(CSMSToCP, `[3,"1",{"idTagInfo":{"status":"Accepted"}}]`)))
	require.NotContains(t, buf.String(), "RFID-SECRET")
	recs := decodeAll(t, &buf)
	require.JSONEq(t, `{"idTag":"TOKEN-0001"}`, string(recs[0].Payload))
	require.Equal(t, `[2,"1","Authorize",{"idTag":"TOKEN-0001"}]`, recs[0].Raw)
	require.Equal(t, true, recs[0].Meta["redacted"])
	require.Equal(t, "Authorize", recs[1].Action)
}

func TestObserverWritesInOrderAndCloseFlushes(t *testing.T) {
	var buf bytes.Buffer
	o := NewObserver(NewWriter(&buf), 16)
	obs := o.FrameObserver()
	raw := []byte(`[2,"1","Heartbeat",{}]`)
	obs(context.Background(), observability.FrameEvent{CPID: "CP9", Version: "1.6", Direction: observability.FrameIn, Raw: raw, Time: t0})
	raw[2] = 'X' // the connection reuses its buffer; the recorder must have copied
	obs(context.Background(), observability.FrameEvent{CPID: "CP9", Version: "1.6", Direction: observability.FrameOut, Raw: []byte(`[3,"1",{}]`), Time: t0})
	require.NoError(t, o.Close())
	obs(context.Background(), observability.FrameEvent{CPID: "CP9", Raw: []byte(`[3,"1",{}]`)}) // after Close: ignored, no panic
	recs := decodeAll(t, &buf)
	require.Len(t, recs, 2)
	require.Equal(t, CPToCSMS, recs[0].Direction)
	require.Equal(t, `[2,"1","Heartbeat",{}]`, recs[0].Raw)
	require.Equal(t, CSMSToCP, recs[1].Direction)
	require.Equal(t, "Heartbeat", recs[1].Action)
	require.Equal(t, "CP9", recs[1].ChargePointID)
}

func TestObserverDropsWhenQueueFullInsteadOfBlocking(t *testing.T) {
	block := make(chan struct{})
	o := NewObserver(NewWriter(&blockingWriter{block: block}), 1)
	obs := o.FrameObserver()
	for i := 0; i < 50; i++ {
		obs(context.Background(), observability.FrameEvent{CPID: "CP", Raw: []byte(`[2,"1","Heartbeat",{}]`)})
	}
	require.Positive(t, o.Dropped())
	close(block)
	require.NoError(t, o.Close())
}

type blockingWriter struct{ block chan struct{} }

func (b *blockingWriter) Write(p []byte) (int, error) { <-b.block; return len(p), nil }

func BenchmarkObserverHotPath(b *testing.B) {
	o := NewObserver(NewWriter(discard{}), 0)
	obs := o.FrameObserver()
	ev := observability.FrameEvent{CPID: "CP", Version: "1.6", Direction: observability.FrameIn, Raw: []byte(`[2,"abc-1","MeterValues",{"connectorId":1,"transactionId":7,"meterValue":[{"timestamp":"2026-07-14T02:00:00Z","sampledValue":[{"value":"1234","unit":"Wh"}]}]}]`)}
	ctx := context.Background()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		obs(ctx, ev)
	}
	b.StopTimer()
	_ = o.Close()
}
