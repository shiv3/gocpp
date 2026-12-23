package txn

import (
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func fakeClock(start time.Time) (*Store, *time.Time) {
	s := New()
	now := start
	s.now = func() time.Time { return now }
	return s, &now
}

func ptr[T any](v T) *T { return &v }

func TestStop16RecordsMeterAndDefaultsTheReason(t *testing.T) {
	s, now := fakeClock(time.Unix(1000, 0).UTC())
	a := s.Start16("CP1", 1, "TAG", 10, time.Time{})
	require.Equal(t, time.Unix(1000, 0).UTC(), a.Started, "a zero charge point timestamp falls back to the store clock")
	require.True(t, a.Active)
	require.Equal(t, 10.0, *a.MeterStart)

	*now = now.Add(time.Minute)
	stopAt := time.Unix(5000, 0).UTC()
	tx, ok := s.Stop16("CP1", 1, 42, stopAt, "")
	require.True(t, ok)
	require.False(t, tx.Active)
	require.Equal(t, 42.0, *tx.MeterStop)
	require.Equal(t, stopAt, *tx.Ended, "the charge point's stop time is kept")
	require.Equal(t, "Local", tx.StoppedReason, "OCPP 1.6 StopTransaction reason defaults to Local")
	require.Equal(t, *now, tx.Updated)

	b := s.Start16("CP1", 1, "TAG", 0, time.Unix(2000, 0).UTC())
	require.Equal(t, time.Unix(2000, 0).UTC(), b.Started)
	tx, _ = s.Stop16("CP1", 2, 1, time.Time{}, "EVDisconnected")
	require.Equal(t, "EVDisconnected", tx.StoppedReason)
	require.Equal(t, *now, *tx.Ended, "without a charge point time the store clock is used")

	_, ok = s.Stop16("CP1", 99, 0, time.Time{}, "")
	require.False(t, ok, "unknown transaction id")
	_, ok = s.Stop16("OTHER", 2, 0, time.Time{}, "")
	require.False(t, ok, "the id is per charge point")
}

func TestTouch16(t *testing.T) {
	s, now := fakeClock(time.Unix(1000, 0).UTC())
	tx := s.Start16("CP1", 1, "TAG", 0, time.Time{})
	require.Equal(t, time.Unix(1000, 0).UTC(), tx.Updated)

	*now = now.Add(time.Hour)
	require.True(t, s.Touch16("CP1", 1))
	got, _ := s.Get("CP1", "1")
	require.Equal(t, *now, got.Updated)
	require.True(t, got.Active)

	require.False(t, s.Touch16("CP1", 2), "unknown id")
	require.False(t, s.Touch16("OTHER", 1), "another charge point")
	s.Stop16("CP1", 1, 0, time.Time{}, "")
	require.False(t, s.Touch16("CP1", 1), "an ended transaction is no longer active")
}

// OCPP 2.0.1 Part 2 E01-E07: TransactionEvent eventType Started/Updated/Ended
// with a seqNo; the CSMS may have restarted, so an unknown id is created.
func TestApplyTransactionEventLifecycle(t *testing.T) {
	s, now := fakeClock(time.Unix(1000, 0).UTC())
	started := time.Unix(900, 0).UTC()

	tx := s.Apply("CP1", Event{Version: "2.0.1", EventType: "Started", TransactionID: "abc", Timestamp: started,
		SeqNo: ptr(int64(0)), EVSEID: 1, ConnectorID: 2, IDToken: "TOKEN", ChargingState: "EVConnected", Meter: ptr(100.0)})
	require.True(t, tx.Active)
	require.Equal(t, "2.0.1", tx.Version)
	require.Equal(t, started, tx.Started)
	require.Equal(t, 1, tx.EVSEID)
	require.Equal(t, 2, tx.ConnectorID)
	require.Equal(t, "TOKEN", tx.IDTag)
	require.Equal(t, "EVConnected", tx.ChargingState)
	require.Equal(t, int64(0), *tx.LastSeqNo)
	require.Equal(t, 100.0, *tx.MeterStart)
	require.Equal(t, int64(1), tx.Seq)

	*now = now.Add(time.Minute)
	// An update changes only the fields it carries.
	tx = s.Apply("CP1", Event{Version: "2.0.1", EventType: "Updated", TransactionID: "abc", SeqNo: ptr(int64(1)), ChargingState: "Charging"})
	require.True(t, tx.Active)
	require.Equal(t, "Charging", tx.ChargingState)
	require.Equal(t, "TOKEN", tx.IDTag, "unreported fields keep their value")
	require.Equal(t, 2, tx.ConnectorID)
	require.Equal(t, int64(1), *tx.LastSeqNo)
	require.Equal(t, int64(1), tx.Seq, "the store sequence number does not change")
	require.Equal(t, *now, tx.Updated)
	require.Equal(t, 100.0, *tx.MeterStart, "an update never touches the start meter")
	require.Nil(t, tx.MeterStop)

	end := time.Unix(1500, 0).UTC()
	tx = s.Apply("CP1", Event{Version: "2.0.1", EventType: "Ended", TransactionID: "abc", Timestamp: end, Meter: ptr(900.0), StoppedReason: "EVDisconnected"})
	require.False(t, tx.Active)
	require.Equal(t, end, *tx.Ended)
	require.Equal(t, 900.0, *tx.MeterStop)
	require.Equal(t, "EVDisconnected", tx.StoppedReason)

	got, ok := s.Get("CP1", "abc")
	require.True(t, ok, "an ended transaction stays inspectable")
	require.False(t, got.Active)
	require.Empty(t, s.List(Filter{ActiveOnly: true}))
}

func TestApplyCreatesUnknownTransactionOnUpdateOrEnd(t *testing.T) {
	s, now := fakeClock(time.Unix(1000, 0).UTC())
	tx := s.Apply("CP1", Event{Version: "2.1", EventType: "Updated", TransactionID: "x1", Meter: ptr(5.0)})
	require.True(t, tx.Active)
	require.Equal(t, *now, tx.Started, "no charge point timestamp: store clock")
	require.Equal(t, 5.0, *tx.MeterStart, "the first reported meter becomes the start meter")

	tx = s.Apply("CP1", Event{Version: "2.1", EventType: "Ended", TransactionID: "x2", Timestamp: time.Unix(1200, 0).UTC(), StoppedReason: "Local"})
	require.False(t, tx.Active)
	require.Nil(t, tx.MeterStop, "no meter reported, none invented")
	require.Equal(t, int64(2), tx.Seq)

	// The same transaction id under another charge point is a different transaction.
	other := s.Apply("CP2", Event{Version: "2.1", EventType: "Started", TransactionID: "x1"})
	require.Equal(t, "CP2", other.CPID)
	require.Equal(t, int64(3), other.Seq)
	require.Len(t, s.List(Filter{ActiveOnly: true}), 2)
	require.Len(t, s.List(Filter{CPID: "CP2"}), 1)
}

func TestGetPrefersTheMostRecentEndedTransaction(t *testing.T) {
	// A 2.x charge point may reuse a transaction id after the earlier one ended.
	s, now := fakeClock(time.Unix(1000, 0).UTC())
	s.Apply("CP1", Event{Version: "2.0.1", EventType: "Ended", TransactionID: "same", StoppedReason: "first"})
	*now = now.Add(time.Hour)
	s.Apply("CP1", Event{Version: "2.0.1", EventType: "Ended", TransactionID: "same", StoppedReason: "second"})
	got, ok := s.Get("CP1", "same")
	require.True(t, ok)
	require.Equal(t, "second", got.StoppedReason)

	// An active transaction wins over an ended one with the same id.
	s.Apply("CP1", Event{Version: "2.0.1", EventType: "Started", TransactionID: "same"})
	got, _ = s.Get("CP1", "same")
	require.True(t, got.Active)

	_, ok = s.Get("CP1", "nope")
	require.False(t, ok)
}

func TestEndAllReturnsInCreationOrder(t *testing.T) {
	s, _ := fakeClock(time.Unix(1000, 0).UTC())
	for _, c := range []int{3, 1, 2} {
		s.Start16("CP1", c, "T", 0, time.Time{})
	}
	s.Start16("CP2", 1, "T", 0, time.Time{})
	ended := s.EndAll("CP1", "Reboot")
	require.Len(t, ended, 3)
	for i, tx := range ended {
		require.Equal(t, int64(i+1), tx.Seq, "ordered by Seq, not by map iteration")
		require.Equal(t, "Reboot", tx.StoppedReason)
		require.False(t, tx.Active)
	}
	require.Len(t, s.List(Filter{ActiveOnly: true}), 1, "other charge points are untouched")
	require.Empty(t, s.EndAll("CP9", "x"))
}

func TestListIsOrderedAndNeverNil(t *testing.T) {
	s := New()
	require.NotNil(t, s.List(Filter{}), "an empty store lists as [] for the JSON API")
	require.Empty(t, s.List(Filter{}))
}
