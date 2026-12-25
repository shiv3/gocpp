// Package ir is the version-agnostic intermediate representation used by codegen.
package ir

// Kind enumerates the scalar/composite kinds the generator understands.
type Kind int

const (
	TypeString Kind = iota
	TypeInt64       // JSON Schema "integer"; always 64-bit, see assignScalar
	TypeNumber      // decimal
	TypeBool
	TypeDateTime
	TypeEnumRef
	TypeStructRef
	TypeSlice
	TypeMap
	TypeRaw // schema property with no type: any JSON value
)

// Field is one property of a message or nested struct.
type Field struct {
	GoName    string // exported Go field name
	JSONName  string // wire name
	Type      Kind
	ElemType  Kind   // for TypeSlice
	EnumName  string // for TypeEnumRef
	StructRef string // for TypeStructRef
	Required  bool
	MaxLength int // 0 = none
}

// GoType renders the Go type expression for this field.
func (f Field) GoType() string {
	base := f.baseType()
	// Slices, maps and json.RawMessage are already nilable; "absent" is their
	// zero value, so they are never pointers.
	if !f.Required && f.Type != TypeSlice && f.Type != TypeMap && f.Type != TypeRaw {
		return "*" + base
	}
	return base
}

func (f Field) baseType() string {
	switch f.Type {
	case TypeString:
		return "string"
	case TypeInt64:
		return "int64"
	case TypeNumber:
		return "types.Decimal"
	case TypeBool:
		return "bool"
	case TypeDateTime:
		return "time.Time"
	case TypeEnumRef:
		return f.EnumName
	case TypeStructRef:
		return f.StructRef
	case TypeSlice:
		return "[]" + (Field{Type: f.ElemType, EnumName: f.EnumName, StructRef: f.StructRef, Required: true}).baseType()
	case TypeMap:
		return "map[string]any"
	case TypeRaw:
		return "json.RawMessage"
	default:
		return "any"
	}
}

// Struct is a generated message or nested object.
type Struct struct {
	GoName string
	Fields []Field
	// AdditionalProperties is true when the schema does not forbid unknown
	// properties (no "additionalProperties": false). Such structs carry an Extra
	// map so the unknown properties survive a decode/encode round trip.
	AdditionalProperties bool
}

// Enum is a named string enum with allowed values.
type Enum struct {
	GoName string
	Values []string // wire values
	// Untyped renders the constants as untyped string constants. Used for the
	// named "...EnumType" definitions of the 2.x schemas, whose fields stay
	// plain strings: an untyped constant assigns to such a field today and to
	// the named type should the field type change later.
	Untyped bool
}

// Message binds a request/response struct pair to an action and direction.
type Message struct {
	Action         string
	Direction      string // "SentByCP" or "SentByCSMS"
	Request        string // request struct GoName
	Response       string // response struct GoName ("" for SEND)
	RequestSchema  string // request schema filename
	ResponseSchema string // response schema filename ("" for SEND)
	IsSend         bool   // OCPP 2.1 SEND: unconfirmed, no response
}

// File is the full IR for one version, ready to render.
type File struct {
	Version  string // "v16"
	Package  string // "messages"
	Structs  []Struct
	Enums    []Enum
	Messages []Message
}
