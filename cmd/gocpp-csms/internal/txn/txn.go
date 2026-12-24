// Package txn is the transaction store of gocpp-csms serve mode: the
// transactions charge points report, per charge point and connector.
//
// OCPP 1.6 transactions get their id from the store (StartTransaction): a
// process-wide counter starting at 1. OCPP 2.x transactions carry the id the
// charge point chose (TransactionEvent transactionInfo.transactionId); the
// store keys them by charge point and that id. Every transaction also gets a
// store sequence number (Seq) in creation order.
package txn

import (
	"cmp"
	"container/list"
	"slices"
	"strconv"
	"sync"
	"time"
)

// MaxEnded is the number of ended transactions kept for inspection.
const MaxEnded = 1000

// DefaultMaxActive is the default bound of active transactions kept (all
// charge points together), see NewBounded.
const DefaultMaxActive = 100000

// EvictedReason is the StoppedReason of an active transaction the store ended
// to stay within its bound.
const EvictedReason = "Evicted"

// Transaction is one transaction as last reported by the charge point.
type Transaction struct {
	Seq           int64      `json:"seq"`
	CPID          string     `json:"cpId"`
	Version       string     `json:"version"`
	ID            string     `json:"transactionId"`
	EVSEID        int        `json:"evseId,omitempty"`
	ConnectorID   int        `json:"connectorId"`
	IDTag         string     `json:"idTag,omitempty"`
	MeterStart    *float64   `json:"meterStart,omitempty"`
	MeterStop     *float64   `json:"meterStop,omitempty"`
	ChargingState string     `json:"chargingState,omitempty"`
	StoppedReason string     `json:"stoppedReason,omitempty"`
	LastSeqNo     *int64     `json:"lastSeqNo,omitempty"`
	Started       time.Time  `json:"started"`
	Updated       time.Time  `json:"updated"`
	Ended         *time.Time `json:"ended,omitempty"`
	Active        bool       `json:"active"`
}

type key struct{ cp, id string }

// connKey is a 1.6 connector of a charge point.
type connKey struct {
	cp        string
	connector int
}

// entry is an active transaction and its place in the recency list.
type entry struct {
	t    *Transaction
	elem *list.Element // of lru, value key
	ck   *connKey      // 1.6: index key in conn16, as inserted
}

// Store is safe for concurrent use.
type Store struct {
	mu     sync.Mutex
	nextID int64 // 1.6 transaction ids
	seq    int64
	active map[key]*entry
	lru    *list.List        // active keys, least recently updated first
	conn16 map[connKey][]key // active 1.6 transactions per connector
	max    int               // bound of active; 0 = unlimited
	ended  []Transaction     // oldest first, at most MaxEnded
	now    func() time.Time
}

// New returns an empty store keeping at most DefaultMaxActive active
// transactions.
func New() *Store { return NewBounded(DefaultMaxActive) }

// NewBounded returns an empty store keeping at most maxActive active
// transactions (0 = unlimited). A charge point that never ends its
// transactions would otherwise grow the store without bound: when a new
// transaction would exceed the bound, the least recently updated active one
// is ended with StoppedReason EvictedReason and kept among the ended ones.
func NewBounded(maxActive int) *Store {
	return &Store{
		active: map[key]*entry{},
		lru:    list.New(),
		conn16: map[connKey][]key{},
		max:    max(maxActive, 0),
		now:    time.Now,
	}
}

// addLocked inserts a new active transaction, evicting the least recently
// updated one when the bound is reached.
func (s *Store) addLocked(k key, t *Transaction) {
	for s.max > 0 && len(s.active) >= s.max {
		oldest := s.lru.Front().Value.(key)
		s.endLocked(oldest, s.active[oldest].t, s.now(), EvictedReason)
	}
	e := &entry{t: t, elem: s.lru.PushBack(k)}
	if t.Version == "1.6" {
		e.ck = &connKey{k.cp, t.ConnectorID}
		s.conn16[*e.ck] = append(s.conn16[*e.ck], k)
	}
	s.active[k] = e
}

// touchLocked marks an active transaction as the most recently updated.
func (s *Store) touchLocked(e *entry) { s.lru.MoveToBack(e.elem) }

// Start16 records a 1.6 StartTransaction and returns the transaction with its
// new id. A transaction still active on the same connector is ended first
// (reason "Replaced").
func (s *Store) Start16(cpID string, connectorID int, idTag string, meterStart float64, ts time.Time) Transaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for _, k := range slices.Clone(s.conn16[connKey{cpID, connectorID}]) {
		s.endLocked(k, s.active[k].t, now, "Replaced")
	}
	s.nextID++
	s.seq++
	ms := meterStart
	t := &Transaction{
		Seq:         s.seq,
		CPID:        cpID,
		Version:     "1.6",
		ID:          formatID(s.nextID),
		ConnectorID: connectorID,
		IDTag:       idTag,
		MeterStart:  &ms,
		Started:     orNow(ts, now),
		Updated:     now,
		Active:      true,
	}
	s.addLocked(key{cpID, t.ID}, t)
	return *t
}

// Stop16 records a 1.6 StopTransaction. ok is false for an unknown or already
// ended transaction id.
func (s *Store) Stop16(cpID string, id int64, meterStop float64, ts time.Time, reason string) (Transaction, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key{cpID, formatID(id)}
	e, ok := s.active[k]
	if !ok {
		return Transaction{}, false
	}
	t := e.t
	ms := meterStop
	t.MeterStop = &ms
	end := orNow(ts, s.now())
	if reason == "" {
		reason = "Local"
	}
	return s.endLocked(k, t, end, reason), true
}

// Touch16 marks a 1.6 transaction as updated (MeterValues with a
// transactionId). It reports whether the transaction is active.
func (s *Store) Touch16(cpID string, id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.active[key{cpID, formatID(id)}]
	if ok {
		e.t.Updated = s.now()
		s.touchLocked(e)
	}
	return ok
}

// Event is a 2.x TransactionEvent as far as the store needs it.
type Event struct {
	Version       string
	EventType     string // Started, Updated, Ended
	TransactionID string
	Timestamp     time.Time
	SeqNo         *int64
	EVSEID        int
	ConnectorID   int
	IDToken       string
	ChargingState string
	StoppedReason string
	Meter         *float64 // Energy.Active.Import.Register in Wh, if reported
}

// Apply records a 2.x TransactionEvent. An Updated or Ended event for an
// unknown transaction creates it (the CSMS may have restarted). An event for
// a transaction among the kept ended ones (a retried Ended whose answer was
// lost, 2.0.1 Part 2 E13, or an Updated delivered after the Ended) changes
// nothing and returns the ended transaction; one the store evicted is created
// again.
func (s *Store) Apply(cpID string, ev Event) Transaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	k := key{cpID, ev.TransactionID}
	var t *Transaction
	if e, ok := s.active[k]; ok {
		t = e.t
		s.touchLocked(e)
	} else if ended, ok := s.endedLocked(k); ok {
		return ended
	} else {
		s.seq++
		t = &Transaction{
			Seq:     s.seq,
			CPID:    cpID,
			Version: ev.Version,
			ID:      ev.TransactionID,
			Started: orNow(ev.Timestamp, now),
			Active:  true,
		}
		if ev.Meter != nil {
			m := *ev.Meter
			t.MeterStart = &m
		}
		s.addLocked(k, t)
	}
	t.Updated = now
	if ev.EVSEID != 0 {
		t.EVSEID = ev.EVSEID
	}
	if ev.ConnectorID != 0 {
		t.ConnectorID = ev.ConnectorID
	}
	if ev.IDToken != "" {
		t.IDTag = ev.IDToken
	}
	if ev.ChargingState != "" {
		t.ChargingState = ev.ChargingState
	}
	if ev.SeqNo != nil {
		n := *ev.SeqNo
		t.LastSeqNo = &n
	}
	if ev.EventType != "Ended" {
		return *t
	}
	if ev.Meter != nil {
		m := *ev.Meter
		t.MeterStop = &m
	}
	return s.endLocked(k, t, orNow(ev.Timestamp, now), ev.StoppedReason)
}

// endLocked moves an active transaction to the ended list.
func (s *Store) endLocked(k key, t *Transaction, at time.Time, reason string) Transaction {
	if e, ok := s.active[k]; ok {
		s.lru.Remove(e.elem)
		delete(s.active, k)
		if e.ck != nil {
			ks := slices.DeleteFunc(s.conn16[*e.ck], func(x key) bool { return x == k })
			if len(ks) == 0 {
				delete(s.conn16, *e.ck)
			} else {
				s.conn16[*e.ck] = ks
			}
		}
	}
	t.Active = false
	t.Ended = &at
	t.Updated = s.now()
	if reason != "" {
		t.StoppedReason = reason
	}
	s.ended = append(s.ended, *t)
	if len(s.ended) > MaxEnded {
		s.ended = slices.Delete(s.ended, 0, len(s.ended)-MaxEnded)
	}
	return *t
}

// endedLocked finds the most recent kept ended transaction of k. One the
// store evicted (EvictedReason) does not count: the charge point never ended
// it, so its next event brings it back.
func (s *Store) endedLocked(k key) (Transaction, bool) {
	for i := len(s.ended) - 1; i >= 0; i-- {
		if s.ended[i].CPID == k.cp && s.ended[i].ID == k.id {
			if s.ended[i].StoppedReason == EvictedReason {
				return Transaction{}, false
			}
			return s.ended[i], true
		}
	}
	return Transaction{}, false
}

// EndAll ends every active transaction of a charge point (for example after a
// reboot) and returns them.
func (s *Store) EndAll(cpID, reason string) []Transaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var out []Transaction
	for k, e := range s.active {
		if k.cp == cpID {
			out = append(out, s.endLocked(k, e.t, now, reason))
		}
	}
	sortBySeq(out)
	return out
}

// Get returns a transaction (active or among the kept ended ones).
func (s *Store) Get(cpID, id string) (Transaction, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.active[key{cpID, id}]; ok {
		return *e.t, true
	}
	for i := len(s.ended) - 1; i >= 0; i-- {
		if s.ended[i].CPID == cpID && s.ended[i].ID == id {
			return s.ended[i], true
		}
	}
	return Transaction{}, false
}

// Filter selects transactions in List.
type Filter struct {
	CPID       string // empty = every charge point
	ActiveOnly bool
}

// List returns the matching transactions ordered by Seq.
func (s *Store) List(f Filter) []Transaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Transaction{}
	for _, e := range s.active {
		if f.CPID == "" || e.t.CPID == f.CPID {
			out = append(out, *e.t)
		}
	}
	if !f.ActiveOnly {
		for _, t := range s.ended {
			if f.CPID == "" || t.CPID == f.CPID {
				out = append(out, t)
			}
		}
	}
	sortBySeq(out)
	return out
}

func sortBySeq(ts []Transaction) {
	slices.SortFunc(ts, func(a, b Transaction) int { return cmp.Compare(a.Seq, b.Seq) })
}

func orNow(ts, now time.Time) time.Time {
	if ts.IsZero() {
		return now
	}
	return ts
}

func formatID(id int64) string {
	return strconv.FormatInt(id, 10)
}
