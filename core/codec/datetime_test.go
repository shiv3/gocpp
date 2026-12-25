package codec_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/codec"
	"github.com/shiv3/gocpp/core/types"
	m16 "github.com/shiv3/gocpp/v16/messages"
	m201 "github.com/shiv3/gocpp/v201/messages"
	m21 "github.com/shiv3/gocpp/v21/messages"
	"github.com/stretchr/testify/require"
)

// OCPP 2.0.1 Part 2 §2.1, primitive datatype dateTime: "The number of decimal
// places SHALL NOT exceed the maximum of 3"; UTC ("Z") is strongly recommended.
var tokyo = time.FixedZone("JST", 9*3600)

func TestMarshalWire_V201TimeIsUTCWithAtMostThreeDigits(t *testing.T) {
	now := time.Date(2026, 12, 24, 1, 59, 24, 910451465, tokyo)

	// The plain encoder writes nine digits and the local offset.
	raw, err := codec.Marshal(m201.HeartbeatResponse{CurrentTime: now})
	require.NoError(t, err)
	require.JSONEq(t, `{"currentTime":"2026-12-24T01:59:24.910451465+09:00"}`, string(raw))

	b, err := codec.MarshalWire(m201.HeartbeatResponse{CurrentTime: now})
	require.NoError(t, err)
	require.Equal(t, `{"currentTime":"2026-12-23T16:59:24.91Z"}`, string(b), "UTC, truncated to milliseconds")

	b, err = codec.MarshalWire(&m21.HeartbeatResponse{CurrentTime: now})
	require.NoError(t, err)
	require.Equal(t, `{"currentTime":"2026-12-23T16:59:24.91Z"}`, string(b), "2.1 and pointers too")
}

func TestMarshalWire_NestedOptionalAndArrayTimes(t *testing.T) {
	ts := time.Date(2026, 1, 2, 3, 4, 5, 123456789, tokyo)
	start := ts.Add(time.Hour)
	req := m201.MeterValuesRequest{
		EVSEID: 1,
		MeterValue: []m201.MeterValueType{
			{Timestamp: ts, SampledValue: []m201.SampledValueType{{Value: types.RequireFromString("1.5")}}},
			{Timestamp: ts.Add(time.Second), SampledValue: []m201.SampledValueType{{Value: types.NewFromInt(2)}}},
		},
	}
	b, err := codec.MarshalWire(req)
	require.NoError(t, err)
	require.Equal(t,
		`{"evseId":1,"meterValue":[{"sampledValue":[{"value":1.5}],"timestamp":"2026-01-01T18:04:05.123Z"},`+
			`{"sampledValue":[{"value":2}],"timestamp":"2026-01-01T18:04:06.123Z"}]}`, string(b),
		"every other byte (key order, numbers) is kept")

	prof := m201.SetChargingProfileRequest{EVSEID: 1, ChargingProfile: m201.ChargingProfileType{
		ID: 1, ChargingProfileKind: "Absolute", ChargingProfilePurpose: "TxDefaultProfile",
		ChargingSchedule: []m201.ChargingScheduleType{{ID: 1, ChargingRateUnit: "W", StartSchedule: &start,
			ChargingSchedulePeriod: []m201.ChargingSchedulePeriodType{{StartPeriod: 0, Limit: types.NewFromInt(1)}}}},
	}}
	b, err = codec.MarshalWire(prof)
	require.NoError(t, err)
	var back struct {
		ChargingProfile struct {
			ChargingSchedule []struct {
				StartSchedule string `json:"startSchedule"`
			} `json:"chargingSchedule"`
		} `json:"chargingProfile"`
	}
	require.NoError(t, json.Unmarshal(b, &back))
	require.Equal(t, "2026-01-01T19:04:05.123Z", back.ChargingProfile.ChargingSchedule[0].StartSchedule)
}

func TestMarshalWire_ConformingTimesAndOtherTypesUntouched(t *testing.T) {
	utc := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	b, err := codec.MarshalWire(m201.HeartbeatResponse{CurrentTime: utc})
	require.NoError(t, err)
	require.Equal(t, `{"currentTime":"2026-01-02T03:04:05Z"}`, string(b))

	// OCPP 1.6 has no digit limit (1.6 §3.15); its wire output is unchanged.
	local := time.Date(2026, 1, 2, 3, 4, 5, 123456789, tokyo)
	b, err = codec.MarshalWire(m16.HeartbeatResponse{CurrentTime: local})
	require.NoError(t, err)
	require.Equal(t, `{"currentTime":"2026-01-02T03:04:05.123456789+09:00"}`, string(b))

	type own struct {
		At time.Time `json:"at"`
	}
	b, err = codec.MarshalWire(own{At: local})
	require.NoError(t, err)
	require.Equal(t, `{"at":"2026-01-02T03:04:05.123456789+09:00"}`, string(b), "user types are left alone")
}

// A text field holding a date-like string is not a time position and is kept.
func TestMarshalWire_StringFieldsThatLookLikeTimesAreKept(t *testing.T) {
	data := json.RawMessage(`"2026-01-02T03:04:05.123456789+09:00"`)
	b, err := codec.MarshalWire(m201.DataTransferRequest{VendorID: "2026-01-02T03:04:05.123456789+09:00", Data: data})
	require.NoError(t, err)
	require.Contains(t, string(b), `"vendorId":"2026-01-02T03:04:05.123456789+09:00"`)
	require.Contains(t, string(b), `"data":"2026-01-02T03:04:05.123456789+09:00"`)
}

// Inbound parsing is unchanged: nine digits and any offset still decode.
func TestUnmarshal_AcceptsNineDigitsAndOffsets(t *testing.T) {
	var r m201.HeartbeatResponse
	require.NoError(t, codec.Unmarshal([]byte(`{"currentTime":"2026-12-24T01:59:24.910451465+09:00"}`), &r))
	require.Equal(t, 910451465, r.CurrentTime.Nanosecond())
}
