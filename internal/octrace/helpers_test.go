package octrace

import (
	"bufio"
	"bytes"
	"encoding/json"
	"testing"

	"github.com/shiv3/gocpp/internal/octrace/octracetest"
	"github.com/stretchr/testify/require"
)

// decodeAll parses every line written so far.
func decodeAll(t *testing.T, b *bytes.Buffer) []Record {
	t.Helper()
	var out []Record
	sc := bufio.NewScanner(bytes.NewReader(b.Bytes()))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var r Record
		require.NoError(t, json.Unmarshal(sc.Bytes(), &r), sc.Text())
		out = append(out, r)
	}
	return out
}

func TestHelperSchemaAcceptsWrittenLines(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	for _, raw := range []string{
		`[2,"1","BootNotification",{"chargePointVendor":"V","chargePointModel":"M"}]`,
		`[3,"1",{"status":"Accepted"}]`,
		`[4,"2","InternalError","x",{}]`,
		`[4,"3"]`,
		`[2,"4","Heartbeat"]`,
	} {
		require.NoError(t, w.Record(frame(CPToCSMS, raw)))
	}
	s := octracetest.Schema(t)
	for _, l := range lines(&buf) {
		octracetest.ValidateLine(t, s, []byte(l))
	}
}
