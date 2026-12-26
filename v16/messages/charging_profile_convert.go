// Package messages holds the OCPP 1.6 request and response types, generated
// from the OCA JSON schemas, plus a few hand-written helpers.
package messages

import "time"

// OCPP 1.6 defines the charging profile twice with identical fields: inline in
// SetChargingProfile (csChargingProfiles) and in RemoteStartTransaction
// (chargingProfile). The generated types therefore have distinct enum types for
// the same values. These helpers turn one into the other, so a profile built
// once can be sent in both messages. Pointer fields and the schedule are
// copied, the result shares no memory with the receiver.

// ToChargingProfile returns p as the RemoteStartTransaction charging profile.
func (p CsChargingProfiles) ToChargingProfile() ChargingProfile {
	out := ChargingProfile{
		ChargingProfileID:      p.ChargingProfileID,
		ChargingProfileKind:    ChargingProfileChargingProfileKind(p.ChargingProfileKind),
		ChargingProfilePurpose: ChargingProfileChargingProfilePurpose(p.ChargingProfilePurpose),
		ChargingSchedule:       p.ChargingSchedule.clone(),
		StackLevel:             p.StackLevel,
		TransactionID:          cloneP(p.TransactionID),
		ValidFrom:              cloneP(p.ValidFrom),
		ValidTo:                cloneP(p.ValidTo),
	}
	if p.RecurrencyKind != nil {
		k := ChargingProfileRecurrencyKind(*p.RecurrencyKind)
		out.RecurrencyKind = &k
	}
	return out
}

// ToCsChargingProfiles returns p as the SetChargingProfile charging profile.
func (p ChargingProfile) ToCsChargingProfiles() CsChargingProfiles {
	out := CsChargingProfiles{
		ChargingProfileID:      p.ChargingProfileID,
		ChargingProfileKind:    CsChargingProfilesChargingProfileKind(p.ChargingProfileKind),
		ChargingProfilePurpose: CsChargingProfilesChargingProfilePurpose(p.ChargingProfilePurpose),
		ChargingSchedule:       p.ChargingSchedule.clone(),
		StackLevel:             p.StackLevel,
		TransactionID:          cloneP(p.TransactionID),
		ValidFrom:              cloneP(p.ValidFrom),
		ValidTo:                cloneP(p.ValidTo),
	}
	if p.RecurrencyKind != nil {
		k := CsChargingProfilesRecurrencyKind(*p.RecurrencyKind)
		out.RecurrencyKind = &k
	}
	return out
}

// NewSetChargingProfileRequest builds a SetChargingProfile request for
// connectorID from a RemoteStartTransaction-style profile.
func NewSetChargingProfileRequest(connectorID int64, p ChargingProfile) SetChargingProfileRequest {
	return SetChargingProfileRequest{ConnectorID: connectorID, CsChargingProfiles: p.ToCsChargingProfiles()}
}

// WithChargingProfile returns r with its charging profile set to a copy of p, a
// SetChargingProfile-style profile.
func (r RemoteStartTransactionRequest) WithChargingProfile(p CsChargingProfiles) RemoteStartTransactionRequest {
	cp := p.ToChargingProfile()
	r.ChargingProfile = &cp
	return r
}

func (s ChargingSchedule) clone() ChargingSchedule {
	out := s
	out.Duration = cloneP(s.Duration)
	out.MinChargingRate = cloneP(s.MinChargingRate)
	out.StartSchedule = cloneP[time.Time](s.StartSchedule)
	if s.ChargingSchedulePeriod != nil {
		out.ChargingSchedulePeriod = make([]ChargingSchedulePeriod, len(s.ChargingSchedulePeriod))
		for i, per := range s.ChargingSchedulePeriod {
			per.NumberPhases = cloneP(per.NumberPhases)
			out.ChargingSchedulePeriod[i] = per
		}
	}
	return out
}

func cloneP[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
