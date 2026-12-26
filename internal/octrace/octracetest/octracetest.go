// Package octracetest checks trace lines against the Open OCPP Trace v1.1 JSON
// schema. It is imported by tests only.
package octracetest

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/require"
)

//go:embed testdata/trace-record-v1.1.schema.json
var schemaDoc []byte

// Schema is the compiled v1.1 record schema.
func Schema(t testing.TB) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaDoc))
	require.NoError(t, err)
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	require.NoError(t, c.AddResource("trace-record-v1.1.json", doc))
	s, err := c.Compile("trace-record-v1.1.json")
	require.NoError(t, err)
	return s
}

// ValidateLine fails the test unless line is a schema-valid trace record, and
// returns it decoded.
func ValidateLine(t testing.TB, s *jsonschema.Schema, line []byte) map[string]any {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(line))
	require.NoError(t, err, string(line))
	require.NoError(t, s.Validate(v), string(line))
	var m map[string]any
	require.NoError(t, json.Unmarshal(line, &m))
	_, err = time.Parse(time.RFC3339Nano, m["timestamp"].(string))
	require.NoError(t, err)
	return m
}
