// Package schema provides JSON Schema validation backed by santhosh-tekuri/jsonschema.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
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
	c.RegisterFormat(dateTimeFormat)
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
	// Pointer is the JSON pointer of the first leaf violation ("" for the root).
	Pointer string
	// Missing lists the absent properties of a "required" violation.
	Missing []string
	err     error
}

func (e *ViolationError) Error() string { return e.err.Error() }

// Description is a short, single-line text for a CALLERROR errorDescription
// (OCPP-J 1.6 §4.2.3 and OCPP 2.0.1 Part 4 §4.2.3: string[255]): the keyword
// and location of the first violation, for example
// `schema violation (required) at /: missing "connectorId"`. Unlike Error it
// names neither the schema file nor its URL, so it does not disclose the
// server's paths, and it does not list every violation.
func (e *ViolationError) Description() string {
	var b strings.Builder
	b.WriteString("schema violation")
	if e.Keyword != "" {
		b.WriteString(" (" + e.Keyword + ")")
	}
	ptr := e.Pointer
	if ptr == "" {
		ptr = "/"
	}
	b.WriteString(" at " + strconv.Quote(ptr))
	if len(e.Missing) > 0 {
		b.WriteString(": missing")
		for i, m := range e.Missing {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(" " + strconv.Quote(m))
		}
	}
	return b.String()
}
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
			if !ve.AtRoot {
				ve.Pointer = jsonPointer(leaves[0].InstanceLocation)
			}
			if req, ok := leaves[0].ErrorKind.(*kind.Required); ok {
				ve.Missing = append([]string(nil), req.Missing...)
			}
		}
	}
	return ve
}

// jsonPointer renders an instance location as an RFC 6901 JSON pointer.
func jsonPointer(loc []string) string {
	var b strings.Builder
	esc := strings.NewReplacer("~", "~0", "/", "~1")
	for _, t := range loc {
		b.WriteString("/" + esc.Replace(t))
	}
	return b.String()
}
