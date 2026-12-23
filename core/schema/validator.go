// Package schema provides JSON Schema validation backed by santhosh-tekuri/jsonschema.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Validator validates raw JSON against a compiled OCPP schema.
type Validator struct {
	schema *jsonschema.Schema
	name   string
	// doc is the raw schema document; the lenient coercion pass walks it to
	// learn each field's declared type and format.
	doc any
	// in holds the property names and string enum values of the schema so the
	// lenient decoder can reuse them instead of allocating.
	in *interner
	// coercible is false when the schema declares no string, integer, number or
	// boolean value anywhere, so lenient coercion can never change a payload.
	coercible bool
	// emptyOK is true when the lenient path accepts "{}" unchanged and without
	// soft findings (computed at construction); see ValidateLenientWith.
	emptyOK bool
}

// New compiles the named schema file from the given filesystem.
func New(fsys fs.FS, name string) (*Validator, error) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, fmt.Errorf("read schema %s: %w", name, err)
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse schema %s: %w", name, err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(name, doc); err != nil {
		return nil, fmt.Errorf("add schema %s: %w", name, err)
	}
	s, err := c.Compile(name)
	if err != nil {
		return nil, fmt.Errorf("compile schema %s: %w", name, err)
	}
	v := &Validator{schema: s, name: name, doc: doc, in: newInterner(), coercible: hasCoercibleLeaf(doc)}
	collectSchemaStrings(doc, v.in)
	if out, soft, err := v.ValidateLenientWith([]byte("{}"), LenientOptions{}); err == nil && len(soft) == 0 && string(out) == "{}" {
		v.emptyOK = true
	}
	return v, nil
}

// hasCoercibleLeaf reports whether doc declares a "type" that lenient coercion
// can act on (string, integer, number, boolean) anywhere.
func hasCoercibleLeaf(doc any) bool {
	switch n := doc.(type) {
	case map[string]any:
		for k, child := range n {
			if k == "type" {
				if t, ok := child.(string); ok {
					switch t {
					case "string", "integer", "number", "boolean":
						return true
					}
				}
			}
			if hasCoercibleLeaf(child) {
				return true
			}
		}
	case []any:
		for _, child := range n {
			if hasCoercibleLeaf(child) {
				return true
			}
		}
	}
	return false
}

// collectSchemaStrings adds every property name and string enum value in doc to in.
func collectSchemaStrings(doc any, in *interner) {
	switch n := doc.(type) {
	case map[string]any:
		if props, ok := n["properties"].(map[string]any); ok {
			for k := range props {
				in.add(k)
			}
		}
		if en, ok := n["enum"].([]any); ok {
			for _, e := range en {
				if s, ok := e.(string); ok {
					in.add(s)
				}
			}
		}
		for _, child := range n {
			collectSchemaStrings(child, in)
		}
	case []any:
		for _, child := range n {
			collectSchemaStrings(child, in)
		}
	}
}

// Validate checks raw JSON against the schema.
func (v *Validator) Validate(raw []byte) error {
	// Numbers are read as json.Number, as on the lenient path, so the validator
	// compares their exact values: decoded as float64, 1.0000000000000000001
	// would pass "integer" and strict would accept what lenient rejects.
	var inst any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&inst); err != nil {
		return fmt.Errorf("decode instance: %w", err)
	}
	if err := requireEOF(dec); err != nil {
		return fmt.Errorf("decode instance: %w", err)
	}
	if err := v.schema.Validate(inst); err != nil {
		return newViolation(fmt.Errorf("schema %s: %w", v.name, err), err)
	}
	return nil
}

// errTrailingData reports bytes after the JSON value of a payload.
var errTrailingData = errors.New("invalid character after top-level value")

// requireEOF reports an error when dec has anything but whitespace left after
// the value it decoded: a payload is exactly one JSON value.
func requireEOF(dec *json.Decoder) error {
	if _, err := dec.Token(); err != io.EOF {
		return errTrailingData
	}
	return nil
}

// ViolationError is a schema rejection that records the JSON-Schema keyword of
// the first violation, so callers can pick the matching OCPP-J CALLERROR code.
// Its message is the underlying validator message; errors.As still reaches the
// validator's own error through Unwrap.
type ViolationError struct {
	// Keyword is the failing keyword of the first leaf violation ("required",
	// "type", "enum", "maxLength", ...); empty when it could not be determined.
	Keyword string
	// AtRoot reports that the violation is on the payload itself rather than on
	// one of its properties (for example a payload that is not a JSON object).
	AtRoot bool
	err    error
}

func (e *ViolationError) Error() string { return e.err.Error() }
func (e *ViolationError) Unwrap() error { return e.err }

// newViolation wraps wrapped in a ViolationError carrying the keyword of the
// first leaf of verr (when verr is a validator error).
func newViolation(wrapped, verr error) error {
	ve := &ViolationError{err: wrapped}
	var jve *jsonschema.ValidationError
	if errors.As(verr, &jve) {
		var leaves []*jsonschema.ValidationError
		collectLeaves(jve, &leaves)
		if len(leaves) > 0 {
			ve.Keyword = keywordOf(leaves[0])
			ve.AtRoot = len(leaves[0].InstanceLocation) == 0
		}
	}
	return ve
}
