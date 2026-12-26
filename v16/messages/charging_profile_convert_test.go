package messages_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shiv3/gocpp/core/schema"
	"github.com/shiv3/gocpp/core/types"
	"github.com/shiv3/gocpp/v16/messages"
	v16schemas "github.com/shiv3/gocpp/v16/schemas"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func sampleProfile() messages.CsChargingProfiles {
	from := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	tx := int64(42)
	kind := messages.CsChargingProfilesRecurrencyKindDaily
	dur := int64(3600)
	phases := int64(3)
	minRate := types.New(decimal.RequireFromString("6.5"))
	start := from
	return messages.CsChargingProfiles{
		ChargingProfileID:      7,
		ChargingProfileKind:    messages.CsChargingProfilesChargingProfileKindRecurring,
		ChargingProfilePurpose: messages.CsChargingProfilesChargingProfilePurposeTxProfile,
		RecurrencyKind:         &kind,
		StackLevel:             2,
		TransactionID:          &tx,
		ValidFrom:              &from,
		ValidTo:                &to,
		ChargingSchedule: messages.ChargingSchedule{
			ChargingRateUnit: messages.ChargingScheduleChargingRateUnitA,
			Duration:         &dur,
			MinChargingRate:  &minRate,
			StartSchedule:    &start,
			ChargingSchedulePeriod: []messages.ChargingSchedulePeriod{
				{StartPeriod: 0, Limit: types.New(decimal.RequireFromString("16")), NumberPhases: &phases},
				{StartPeriod: 1800, Limit: types.New(decimal.RequireFromString("10.5"))},
			},
		},
	}
}

// Both messages carry the same JSON for the same profile, in both directions.
func TestChargingProfileConversionKeepsTheWireForm(t *testing.T) {
	cs := sampleProfile()
	rs := cs.ToChargingProfile()

	a, err := json.Marshal(cs)
	require.NoError(t, err)
	b, err := json.Marshal(rs)
	require.NoError(t, err)
	require.JSONEq(t, string(a), string(b))

	back := rs.ToCsChargingProfiles()
	require.Equal(t, cs, back)
	require.Equal(t, messages.ChargingProfileChargingProfileKindRecurring, rs.ChargingProfileKind)
	require.Equal(t, messages.ChargingProfileChargingProfilePurposeTxProfile, rs.ChargingProfilePurpose)
	require.Equal(t, messages.ChargingProfileRecurrencyKindDaily, *rs.RecurrencyKind)
}

func TestChargingProfileConversionOptionalsAbsent(t *testing.T) {
	cs := messages.CsChargingProfiles{
		ChargingProfileID:      1,
		ChargingProfileKind:    messages.CsChargingProfilesChargingProfileKindAbsolute,
		ChargingProfilePurpose: messages.CsChargingProfilesChargingProfilePurposeTxDefaultProfile,
		StackLevel:             0,
		ChargingSchedule:       messages.ChargingSchedule{ChargingRateUnit: messages.ChargingScheduleChargingRateUnitW},
	}
	rs := cs.ToChargingProfile()
	require.Nil(t, rs.RecurrencyKind)
	require.Nil(t, rs.TransactionID)
	require.Nil(t, rs.ValidFrom)
	require.Nil(t, rs.ChargingSchedule.ChargingSchedulePeriod)
	require.Equal(t, cs, rs.ToCsChargingProfiles())
}

// The converted profile shares no memory with the original.
func TestChargingProfileConversionCopies(t *testing.T) {
	cs := sampleProfile()
	rs := cs.ToChargingProfile()
	*rs.TransactionID = 99
	*rs.RecurrencyKind = messages.ChargingProfileRecurrencyKindWeekly
	rs.ChargingSchedule.ChargingSchedulePeriod[0].StartPeriod = 5
	*rs.ChargingSchedule.ChargingSchedulePeriod[0].NumberPhases = 1
	*rs.ValidFrom = rs.ValidFrom.Add(time.Hour)
	require.EqualValues(t, 42, *cs.TransactionID)
	require.Equal(t, messages.CsChargingProfilesRecurrencyKindDaily, *cs.RecurrencyKind)
	require.EqualValues(t, 0, cs.ChargingSchedule.ChargingSchedulePeriod[0].StartPeriod)
	require.EqualValues(t, 3, *cs.ChargingSchedule.ChargingSchedulePeriod[0].NumberPhases)
	require.Equal(t, 3, cs.ValidFrom.Hour())
}

// One profile builds a valid SetChargingProfile and a valid RemoteStartTransaction.
func TestChargingProfileInBothMessagesValidates(t *testing.T) {
	cs := sampleProfile()
	set := messages.SetChargingProfileRequest{ConnectorID: 1, CsChargingProfiles: cs}
	start := messages.RemoteStartTransactionRequest{IDTag: "TAG"}.WithChargingProfile(cs)
	require.Equal(t, set, messages.NewSetChargingProfileRequest(1, *start.ChargingProfile))

	for _, c := range []struct {
		file string
		v    any
	}{{"SetChargingProfile.json", set}, {"RemoteStartTransaction.json", start}} {
		v, err := schema.New(v16schemas.FS, c.file)
		require.NoError(t, err)
		raw, err := json.Marshal(c.v)
		require.NoError(t, err)
		require.NoError(t, v.Validate(raw), "%s: %s", c.file, raw)
	}
}
