package messages_test

import (
	"encoding/json"
	"testing"

	"github.com/shiv3/gocpp/v201/messages"
	"github.com/stretchr/testify/require"
)

// The generated 2.0.1 enums: untyped constants assign to the string fields,
// Valid() checks a received value, and the wire form is the schema value.
func TestEnums_UntypedConstantsAndValid(t *testing.T) {
	resp := messages.BootNotificationResponse{Status: messages.RegistrationStatusEnumTypeAccepted, Interval: 300}
	b, err := json.Marshal(resp)
	require.NoError(t, err)
	require.Contains(t, string(b), `"status":"Accepted"`)

	require.True(t, messages.RegistrationStatusEnumType(resp.Status).Valid())
	require.False(t, messages.RegistrationStatusEnumType("accepted").Valid(), "values are case-sensitive")
	require.True(t, messages.ConnectorStatusEnumType(messages.ConnectorStatusEnumTypeOccupied).Valid())

	var st messages.RegistrationStatusEnumType = messages.RegistrationStatusEnumTypePending
	switch st {
	case messages.RegistrationStatusEnumTypeAccepted, messages.RegistrationStatusEnumTypeRejected:
		t.Fatal("wrong case")
	case messages.RegistrationStatusEnumTypePending:
	}
}
