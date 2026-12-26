package server_test

import (
	"bufio"
	"os"
	"path/filepath"
	"testing"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/servertest"
	"github.com/shiv3/gocpp/cp"
	"github.com/shiv3/gocpp/internal/octrace/octracetest"
	"github.com/stretchr/testify/require"
)

func TestTraceOutputRecordsEveryFrameBothDirections(t *testing.T) {
	out := filepath.Join(t.TempDir(), "trace.jsonl")
	s := servertest.Start(t, []string{"--trace-output", out})
	c := s.MustDial("CP_TRACE", "/ocpp/CP_TRACE")
	_, err := cp.CallRaw(t.Context(), c, "BootNotification", []byte(`{"chargePointVendor":"V","chargePointModel":"M"}`))
	require.NoError(t, err)
	_, err = cp.CallRaw(t.Context(), c, "Heartbeat", []byte(`{}`))
	require.NoError(t, err)
	s.Stop() // flushes the trace

	f, err := os.Open(out)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	schema := octracetest.Schema(t)
	var got [][3]string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		m := octracetest.ValidateLine(t, schema, sc.Bytes())
		require.Equal(t, "CP_TRACE", m["chargePointId"])
		require.Equal(t, "1.6", m["ocppVersion"])
		got = append(got, [3]string{m["direction"].(string), m["messageType"].(string), m["action"].(string)})
	}
	require.Equal(t, [][3]string{
		{"cp-to-csms", "CALL", "BootNotification"},
		{"csms-to-cp", "CALLRESULT", "BootNotification"},
		{"cp-to-csms", "CALL", "Heartbeat"},
		{"csms-to-cp", "CALLRESULT", "Heartbeat"},
	}, got)
}

func TestTraceOutputOffByDefault(t *testing.T) {
	cfg, err := servertest.Parse(nil)
	require.NoError(t, err)
	require.Empty(t, cfg.TraceOutput)
	cfg, err = servertest.Parse([]string{"--trace-output", "x.jsonl"})
	require.NoError(t, err)
	require.Equal(t, "x.jsonl", cfg.TraceOutput)
}
