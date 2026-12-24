package schema_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/shiv3/gocpp/core/schema"
	v16schemas "github.com/shiv3/gocpp/v16/schemas"
	"github.com/stretchr/testify/require"
)

func TestNewErrors(t *testing.T) {
	fsys := fstest.MapFS{
		"notjson.json": {Data: []byte(`{not json`)},
		"badref.json":  {Data: []byte(`{"$ref": "#/definitions/missing"}`)},
		"badtype.json": {Data: []byte(`{"type": "nonsense"}`)},
		"ok.json":      {Data: []byte(`{"type":"object"}`)},
	}
	tests := []struct{ name, file, want string }{
		{"missing file", "absent.json", "read schema absent.json"},
		{"invalid JSON", "notjson.json", "parse schema notjson.json"},
		{"dangling reference", "badref.json", "compile schema badref.json"},
		{"unknown type keyword value", "badtype.json", "compile schema badtype.json"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v, err := schema.New(fsys, tc.file)
			require.Nil(t, v)
			require.ErrorContains(t, err, tc.want)
		})
	}
	v, err := schema.New(fsys, "ok.json")
	require.NoError(t, err)
	require.NoError(t, v.Validate([]byte(`{}`)))
}

func TestViolationErrorKeywordAndRoot(t *testing.T) {
	v, err := schema.New(v16schemas.FS, "BootNotification.json")
	require.NoError(t, err)
	tests := []struct {
		name     string
		payload  string
		keyword  string
		atRoot   bool
		hasKind  bool
		decodeEr bool
	}{
		{"missing required property", `{"chargePointVendor":"X"}`, "required", true, true, false},
		{"maxLength on a property", `{"chargePointVendor":"012345678901234567890123","chargePointModel":"Y"}`, "maxLength", false, true, false},
		{"wrong type on a property", `{"chargePointVendor":1,"chargePointModel":"Y"}`, "type", false, true, false},
		{"payload is not an object", `[1]`, "type", true, true, false},
		{"unknown property", `{"chargePointVendor":"X","chargePointModel":"Y","extra":1}`, "additionalProperties", true, true, false},
		{"not JSON at all", `{`, "", false, false, true},
		{"trailing data after the value", `{"chargePointVendor":"X","chargePointModel":"Y"} {}`, "", false, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := v.Validate([]byte(tc.payload))
			require.Error(t, err)
			var ve *schema.ViolationError
			if tc.decodeEr {
				require.False(t, errors.As(err, &ve), "a decode failure is not a schema violation")
				require.ErrorContains(t, err, "decode instance")
				return
			}
			require.ErrorAs(t, err, &ve)
			require.Equal(t, tc.keyword, ve.Keyword)
			require.Equal(t, tc.atRoot, ve.AtRoot)
			require.NotNil(t, errors.Unwrap(ve), "Unwrap reaches the validator's own error")
			require.Contains(t, ve.Error(), "BootNotification.json")
		})
	}
}

func TestFastDecodeLiteralsMatchEncodingJSON(t *testing.T) {
	// The fast decoder may decline (ok=false, the caller then uses the reference
	// decoder) but whatever it accepts must equal what encoding/json decodes.
	inputs := []string{
		`true`, `false`, `null`, `tru`, `truex`, `nul`, `fals`, `falsee`, `True`, `nulll`,
		`[true,false,null]`, `{"a":true,"b":null,"c":false}`, `{"a":tru}`, `[nul]`, `[truefalse]`,
		`{"a":true }`, ` true `, `"s"`, `-0`, `1e3`, `-`, ``, `[`, `{"a"`,
	}
	for _, in := range inputs {
		t.Run(in, func(t *testing.T) {
			got, ok := schema.FastDecode([]byte(in))
			var want any
			dec := json.NewDecoder(strings.NewReader(in))
			dec.UseNumber()
			refErr := dec.Decode(&want)
			if !ok {
				return // declining is always safe
			}
			require.NoError(t, refErr, "fast decoder accepted input the reference rejects: %q", in)
			require.Equal(t, want, got)
		})
	}
}
