// Package octrace records OCPP-J traffic as Open OCPP Trace v1.1 JSONL: one
// JSON object per frame, both directions.
//
// A Writer turns observed frames (raw text, direction, station id, OCPP
// version) into trace records and appends them to an io.Writer, one flushed line
// per record. Results are matched to their calls by (station, message id) so
// that CALLRESULT / CALLERROR records carry the action of the call they answer.
//
// A frame that cannot be parsed is still written: its raw text is kept and only
// the fields that could be read are filled in (see Record). Producer-specific
// facts go in "meta"; no other top-level field is added.
//
// The package is internal: the format is owned by the Open OCPP Trace
// specification, and exporting a writer from the library is an API decision for
// the module owner.
package octrace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/shiv3/gocpp/core/observability"
)

// SchemaVersion is the trace schema version written to every record.
const SchemaVersion = "1.1"

// Direction is relative to the charge point / CSMS pair.
type Direction string

const (
	CPToCSMS Direction = "cp-to-csms"
	CSMSToCP Direction = "csms-to-cp"
)

// DefaultMaxPending bounds how many unanswered calls are remembered for
// action back-fill.
const DefaultMaxPending = 10000

// Frame is one observed WebSocket text frame.
type Frame struct {
	Time      time.Time // zero means now
	StationID string
	// Version is the OCPP version ("1.6", "2.0.1", "2.1") or the negotiated
	// WebSocket subprotocol ("ocpp1.6", ...). Empty or unknown values leave
	// ocppVersion out of the record.
	Version   string
	Direction Direction
	Raw       []byte
	// WriteError is set for an outbound frame the observing peer failed to send.
	WriteError string
	// Binary marks a frame received as a WebSocket binary message; OCPP-J is
	// text, so it is recorded as malformed with meta.binary set.
	Binary bool
}

// Record is one trace record. Field order is the order written.
type Record struct {
	SchemaVersion string          `json:"schemaVersion"`
	Timestamp     string          `json:"timestamp"`
	OCPPVersion   string          `json:"ocppVersion,omitempty"`
	Transport     string          `json:"transport"`
	ChargePointID string          `json:"chargePointId,omitempty"`
	ConnectorID   *int            `json:"connectorId,omitempty"`
	Direction     Direction       `json:"direction"`
	MessageType   string          `json:"messageType,omitempty"`
	MessageID     string          `json:"messageId,omitempty"`
	Action        string          `json:"action,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
	Raw           string          `json:"raw,omitempty"`
	Error         *RecordError    `json:"error,omitempty"`
	Meta          map[string]any  `json:"meta,omitempty"`
}

// RecordError is the error object of a CALLERROR record.
type RecordError struct {
	Code        string          `json:"code,omitempty"`
	Description string          `json:"description,omitempty"`
	Details     json.RawMessage `json:"details,omitempty"`
}

// Option configures a Writer.
type Option func(*Writer)

// WithRedactor makes the writer pseudonymise idTag/idToken values in payload
// and raw before anything is written.
func WithRedactor(r *Redactor) Option { return func(w *Writer) { w.red = r } }

// WithMaxPending bounds the call-correlation memory (default DefaultMaxPending).
// When full, the oldest unanswered call is forgotten; its result is then
// written without an action.
func WithMaxPending(n int) Option {
	return func(w *Writer) {
		if n > 0 {
			w.maxPending = n
		}
	}
}

// Writer appends trace records to one stream. It is safe for concurrent use.
type Writer struct {
	mu         sync.Mutex
	out        *bufio.Writer
	closer     io.Closer
	red        *Redactor
	maxPending int
	pending    map[pendKey]pendVal
	ring       []pendRef // FIFO of insertions, for bounded eviction
	ringHead   int
	seq        uint64
	err        error
}

type pendKey struct {
	station string
	dir     Direction // direction of the CALL
	id      string
}

type pendVal struct {
	action    string
	connector *int
	seq       uint64
}

type pendRef struct {
	key pendKey
	seq uint64
}

// NewWriter returns a Writer appending to w. If w is an io.Closer, Close
// closes it.
func NewWriter(w io.Writer, opts ...Option) *Writer {
	tw := &Writer{out: bufio.NewWriterSize(w, 32<<10), maxPending: DefaultMaxPending, pending: map[pendKey]pendVal{}}
	if c, ok := w.(io.Closer); ok {
		tw.closer = c
	}
	for _, o := range opts {
		o(tw)
	}
	return tw
}

// OpenFile opens path for appending (created with mode 0600) and returns a
// Writer on it.
func OpenFile(path string, opts ...Option) (*Writer, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return NewWriter(f, opts...), nil
}

// Close flushes and closes the underlying stream.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	err := w.out.Flush()
	if w.closer != nil {
		if cerr := w.closer.Close(); err == nil {
			err = cerr
		}
	}
	return err
}

// Err returns the first write error, if any. Records after a failure are still
// attempted.
func (w *Writer) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// Record converts f into a record and appends it as one flushed line.
func (w *Writer) Record(f Frame) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	rec := w.build(f)
	line, err := json.Marshal(rec)
	if err == nil {
		line = append(line, '\n')
		_, err = w.out.Write(line)
	}
	if err == nil {
		err = w.out.Flush()
	}
	if err != nil && w.err == nil {
		w.err = err
	}
	return err
}

// build parses the frame and updates the correlation state. Callers hold w.mu.
func (w *Writer) build(f Frame) Record {
	ts := f.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	raw := f.Raw
	if w.red != nil {
		raw = w.red.Frame(raw)
	}
	rec := Record{
		SchemaVersion: SchemaVersion,
		Timestamp:     ts.UTC().Format("2006-01-02T15:04:05.000Z07:00"),
		OCPPVersion:   NormalizeVersion(f.Version),
		Transport:     "json",
		ChargePointID: f.StationID,
		Direction:     f.Direction,
	}
	meta := map[string]any{}
	if utf8.Valid(raw) {
		rec.Raw = string(raw)
	} else {
		// json.Marshal would replace invalid bytes; keep the exact bytes aside.
		rec.Raw = strings.ToValidUTF8(string(raw), "\uFFFD")
		meta["rawBase64"] = base64.StdEncoding.EncodeToString(raw)
	}
	if w.red != nil {
		meta["redacted"] = true
	}
	if f.Binary {
		meta["binary"] = true
	}
	if f.WriteError != "" {
		meta["writeError"] = f.WriteError
	}

	var arr []json.RawMessage
	var typ int
	var id string
	parsed := json.Unmarshal(raw, &arr) == nil && len(arr) >= 2 &&
		json.Unmarshal(arr[0], &typ) == nil && json.Unmarshal(arr[1], &id) == nil
	if !parsed {
		meta["malformed"] = "not an OCPP-J array with a numeric message type and a string message id"
		rec.Meta = meta
		return rec
	}
	rec.MessageID = id
	switch typ {
	case 2:
		rec.MessageType = "CALL"
	case 3:
		rec.MessageType = "CALLRESULT"
	case 4:
		rec.MessageType = "CALLERROR"
	default:
		// 5 (CALLRESULTERROR) and 6 (SEND) are OCPP 2.1 types the v1.1 schema
		// has no messageType value for; keep the id and say so in meta.
		meta["messageTypeId"] = typ
		meta["malformed"] = "message type not representable in trace v1.1"
	}
	want := map[int]int{2: 4, 3: 3, 4: 5}[typ]
	if want != 0 && len(arr) != want {
		meta["malformed"] = "wrong element count for the message type"
	}

	ck := pendKey{station: f.StationID, id: id}
	switch typ {
	case 2:
		var action string
		if len(arr) > 2 && json.Unmarshal(arr[2], &action) == nil {
			rec.Action = action
		} else if len(arr) > 2 {
			meta["malformed"] = "action is not a string"
		}
		if len(arr) > 3 {
			rec.Payload = compact(arr[3])
			rec.ConnectorID = connectorOf(rec.Payload)
		}
		ck.dir = f.Direction
		if rec.Action != "" {
			w.remember(ck, pendVal{action: rec.Action, connector: rec.ConnectorID})
		}
	case 3, 4:
		ck.dir = opposite(f.Direction)
		if pv, ok := w.pending[ck]; ok {
			rec.Action = pv.action
			rec.ConnectorID = pv.connector
			delete(w.pending, ck)
		}
		if typ == 3 && len(arr) > 2 {
			rec.Payload = compact(arr[2])
		}
		if typ == 4 && len(arr) > 2 {
			e := &RecordError{}
			_ = json.Unmarshal(arr[2], &e.Code)
			if len(arr) > 3 {
				_ = json.Unmarshal(arr[3], &e.Description)
			}
			if len(arr) > 4 {
				e.Details = compact(arr[4])
			}
			rec.Error = e
		}
		if typ == 4 && rec.Error == nil {
			rec.Error = &RecordError{} // the schema requires error on CALLERROR
		}
	}
	if len(meta) > 0 {
		rec.Meta = meta
	}
	return rec
}

func (w *Writer) remember(k pendKey, v pendVal) {
	w.seq++
	v.seq = w.seq
	w.pending[k] = v
	if len(w.ring) < w.maxPending {
		w.ring = append(w.ring, pendRef{k, v.seq})
		return
	}
	old := w.ring[w.ringHead]
	if cur, ok := w.pending[old.key]; ok && cur.seq == old.seq {
		delete(w.pending, old.key)
	}
	w.ring[w.ringHead] = pendRef{k, v.seq}
	w.ringHead = (w.ringHead + 1) % len(w.ring)
}

func opposite(d Direction) Direction {
	if d == CPToCSMS {
		return CSMSToCP
	}
	return CPToCSMS
}

func compact(m json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	if json.Compact(&b, m) != nil {
		return m
	}
	return b.Bytes()
}

// connectorOf extracts a connector id from a CALL payload: "connectorId" in
// OCPP 1.6, "evse.connectorId" in 2.x. It returns nil when absent or not a
// non-negative integer.
func connectorOf(payload json.RawMessage) *int {
	if !bytes.Contains(payload, []byte(`"connectorId"`)) {
		return nil
	}
	var p struct {
		ConnectorID *int `json:"connectorId"`
		Evse        *struct {
			ConnectorID *int `json:"connectorId"`
		} `json:"evse"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return nil
	}
	c := p.ConnectorID
	if c == nil && p.Evse != nil {
		c = p.Evse.ConnectorID
	}
	if c != nil && *c < 0 {
		return nil
	}
	return c
}

// NormalizeVersion maps a WebSocket subprotocol ("ocpp1.6") or version string
// to the trace ocppVersion ("1.6"); unknown values give "".
func NormalizeVersion(s string) string {
	switch strings.TrimPrefix(s, "ocpp") {
	case "1.6":
		return "1.6"
	case "2.0.1":
		return "2.0.1"
	case "2.0":
		return "2.0"
	case "2.1":
		return "2.1"
	}
	return ""
}

// Observer is an observability.FrameObserver feeding a Writer through a bounded
// queue, so the connection's reader/writer goroutine never waits for the disk.
// Frames arriving while the queue is full are counted in Dropped, not written.
type Observer struct {
	w       *Writer
	ch      chan Frame
	done    chan struct{}
	dropped atomic.Uint64
	once    sync.Once
	closeMu sync.RWMutex
	closed  bool
}

// DefaultQueue is the observer queue length.
const DefaultQueue = 8192

// NewObserver starts the drain goroutine. Close it to flush and close w.
func NewObserver(w *Writer, queue int) *Observer {
	if queue <= 0 {
		queue = DefaultQueue
	}
	o := &Observer{w: w, ch: make(chan Frame, queue), done: make(chan struct{})}
	go func() {
		defer close(o.done)
		for f := range o.ch {
			_ = w.Record(f)
		}
	}()
	return o
}

// FrameObserver returns the callback to install with csms.WithFrameObserver.
// The server side sees inbound frames as cp-to-csms and outbound as csms-to-cp.
func (o *Observer) FrameObserver() observability.FrameObserver {
	return func(_ context.Context, ev observability.FrameEvent) {
		f := Frame{
			Time:      ev.Time,
			StationID: ev.CPID,
			Version:   string(ev.Version),
			Direction: CPToCSMS,
			Raw:       append([]byte(nil), ev.Raw...), // Raw is shared with the connection
		}
		if ev.Direction == observability.FrameOut {
			f.Direction = CSMSToCP
		}
		if ev.Err != nil {
			f.WriteError = ev.Err.Error()
		}
		o.closeMu.RLock()
		defer o.closeMu.RUnlock()
		if o.closed {
			return
		}
		select {
		case o.ch <- f:
		default:
			o.dropped.Add(1)
		}
	}
}

// Dropped is the number of frames lost because the queue was full.
func (o *Observer) Dropped() uint64 { return o.dropped.Load() }

// Close drains the queue and closes the writer.
func (o *Observer) Close() error {
	var err error
	o.once.Do(func() {
		o.closeMu.Lock()
		o.closed = true
		close(o.ch)
		o.closeMu.Unlock()
		<-o.done
		err = o.w.Close()
	})
	return err
}
