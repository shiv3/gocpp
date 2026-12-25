package ir

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The 2.x schemas declare every enum as "#/definitions/<X>EnumType". ADR 0003
// promises enums with Valid(); a $ref to such a definition used to be reduced
// to a plain string with the value list dropped. It now yields a named, untyped
// enum while the field stays a string (additive).
func TestBuildStructTree_RefEnumDefinitionBecomesUntypedEnum(t *testing.T) {
	schema := map[string]any{
		"title": "BootNotificationResponse",
		"type":  "object",
		"definitions": map[string]any{
			"RegistrationStatusEnumType": map[string]any{
				"type": "string", "enum": []any{"Accepted", "Pending", "Rejected"},
			},
			"ReasonEnumType": map[string]any{"type": "string", "enum": []any{"A", "B"}},
		},
		"properties": map[string]any{
			"status":  map[string]any{"$ref": "#/definitions/RegistrationStatusEnumType"},
			"reasons": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/definitions/ReasonEnumType"}},
			"again":   map[string]any{"$ref": "#/definitions/RegistrationStatusEnumType"},
		},
		"required": []any{"status"},
	}
	structs, enums, err := BuildStructTree("BootNotificationResponse", schema)
	require.NoError(t, err)
	require.Equal(t, []Enum{
		{GoName: "ReasonEnumType", Values: []string{"A", "B"}, Untyped: true},
		{GoName: "RegistrationStatusEnumType", Values: []string{"Accepted", "Pending", "Rejected"}, Untyped: true},
	}, sortedEnums(enums), "one enum per definition, deduplicated")
	for _, f := range structs[0].Fields {
		switch f.JSONName {
		case "status", "again":
			require.Equal(t, TypeString, f.Type, "the field type is unchanged")
		case "reasons":
			require.Equal(t, TypeSlice, f.Type)
			require.Equal(t, TypeString, f.ElemType)
		}
	}
}

func sortedEnums(in []Enum) []Enum {
	out := append([]Enum(nil), in...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].GoName < out[j-1].GoName; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
