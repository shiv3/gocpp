package codec

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"time"
)

// OCPP 2.0.1 Part 2 §2.1 (dateTime): "The number of decimal places SHALL NOT
// exceed the maximum of 3"; UTC with a "Z" suffix is strongly recommended.
// encoding/json writes a time.Time as RFC 3339 with up to nine fractional
// digits in the value's own zone, so a 2.x message built from time.Now() is
// non-conformant on the wire. MarshalWire fixes that for the generated 2.x
// message types without a schema registry: it finds the time.Time fields
// through the Go type and rewrites only those values.

// ocpp2MessagePackages are the packages whose types follow the 2.x dateTime
// rule. Types from any other package (1.6, user types) are left untouched.
var ocpp2MessagePackages = []string{
	"github.com/shiv3/gocpp/v201/messages",
	"github.com/shiv3/gocpp/v21/messages",
}

// MarshalWire serializes v like Marshal. When v is (a pointer to) a generated
// OCPP 2.0.1 or 2.1 message type, every time.Time in it is written in UTC
// ("Z") and truncated (never rounded) to at most three fractional digits, as
// OCPP 2.0.1 Part 2 §2.1 requires. Other values encode exactly as Marshal.
func MarshalWire(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil || v == nil {
		return b, err
	}
	rv := reflect.ValueOf(v)
	if !isOCPP2Type(rv.Type()) {
		return b, nil
	}
	return ConformDateTimes(b, rv), nil
}

// ConformDateTimes rewrites the date-times of b, the JSON encoding of v, to UTC
// with at most three fractional digits. Only values at the positions of
// time.Time fields of v's type are touched; b is returned unchanged when every
// time already conforms or cannot be located safely.
func ConformDateTimes(b []byte, v reflect.Value) []byte {
	n := timeTreeOf(v.Type())
	if n == nil || timesConform(v, n, 0) {
		return b
	}
	return rewriteTimes(b, n)
}

func isOCPP2Type(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	p := t.PkgPath()
	for _, want := range ocpp2MessagePackages {
		if p == want {
			return true
		}
	}
	return false
}

// conformTime is the wire form of t under the 2.x rule.
func conformTime(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }

func timeConforms(t time.Time) bool {
	_, off := t.Zone()
	return off == 0 && t.Nanosecond()%int(time.Millisecond) == 0
}

// timeNode describes where time.Time values sit inside a type: leaf is a time,
// fields are the JSON object keys of a struct, elem is the element of a slice,
// array or string-keyed map.
type timeNode struct {
	leaf   bool
	fields map[string]*timeField
	elem   *timeNode
}

type timeField struct {
	index []int
	node  *timeNode
}

func (n *timeNode) child(key string) *timeNode {
	if n == nil {
		return nil
	}
	if n.fields != nil {
		if f := n.fields[key]; f != nil {
			return f.node
		}
		return nil
	}
	return n.elem
}

var (
	timeType      = reflect.TypeOf(time.Time{})
	marshalerType = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
	timeTrees     sync.Map // reflect.Type -> *timeNode (nil: no time inside)
)

func timeTreeOf(t reflect.Type) *timeNode {
	if v, ok := timeTrees.Load(t); ok {
		return v.(*timeNode)
	}
	n := buildTimeTree(t, map[reflect.Type]*timeNode{})
	timeTrees.Store(t, n)
	return n
}

// buildTimeTree returns nil when t holds no time.Time that encoding/json would
// write through time.Time's own encoder.
func buildTimeTree(t reflect.Type, seen map[reflect.Type]*timeNode) *timeNode {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == timeType {
		return &timeNode{leaf: true}
	}
	if n, ok := seen[t]; ok {
		return n // recursive type: the node is being built
	}
	if t.Implements(marshalerType) || reflect.PointerTo(t).Implements(marshalerType) {
		return nil // custom encoding; positions unknown
	}
	switch t.Kind() {
	case reflect.Struct:
		n := &timeNode{fields: map[string]*timeField{}}
		seen[t] = n
		collectFields(t, nil, n, seen)
		if len(n.fields) == 0 {
			delete(seen, t)
			return nil
		}
		return n
	case reflect.Slice, reflect.Array:
		if e := buildTimeTree(t.Elem(), seen); e != nil {
			return &timeNode{elem: e}
		}
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil
		}
		if e := buildTimeTree(t.Elem(), seen); e != nil {
			return &timeNode{elem: e}
		}
	}
	return nil
}

func collectFields(t reflect.Type, prefix []int, n *timeNode, seen map[reflect.Type]*timeNode) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		index := append(append([]int(nil), prefix...), i)
		if f.Anonymous && name == "" {
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				continue // embedded pointers: leave to encoding/json, not located
			}
			if ft.Kind() == reflect.Struct && !ft.Implements(marshalerType) {
				collectFields(ft, index, n, seen)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if c := buildTimeTree(f.Type, seen); c != nil {
			n.fields[name] = &timeField{index: index, node: c}
		}
	}
}

const maxTimeDepth = 64

// timesConform reports whether every time in v (along n) already conforms, in
// which case the encoding needs no rewrite.
func timesConform(v reflect.Value, n *timeNode, depth int) bool {
	if n == nil {
		return true
	}
	if depth > maxTimeDepth {
		return false
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return true
		}
		v = v.Elem()
	}
	if n.leaf {
		if !v.CanInterface() {
			return true
		}
		t, ok := v.Interface().(time.Time)
		return !ok || timeConforms(t)
	}
	switch v.Kind() {
	case reflect.Struct:
		for _, f := range n.fields {
			fv, err := v.FieldByIndexErr(f.index)
			if err != nil {
				continue
			}
			if !timesConform(fv, f.node, depth+1) {
				return false
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if !timesConform(v.Index(i), n.elem, depth+1) {
				return false
			}
		}
	case reflect.Map:
		it := v.MapRange()
		for it.Next() {
			if !timesConform(it.Value(), n.elem, depth+1) {
				return false
			}
		}
	}
	return true
}

type timeEdit struct {
	start, end int
	repl       string
}

// rewriteTimes walks the JSON tokens of b along n and replaces the date-time
// strings at time positions in place, so key order, spacing and every other
// value stay byte-identical. On any surprise it returns b unchanged.
func rewriteTimes(b []byte, root *timeNode) []byte {
	type frame struct {
		node    *timeNode
		obj     bool
		wantKey bool
		next    *timeNode // object: the node of the value after the key just read
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	var (
		stack []frame
		edits []timeEdit
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			break // io.EOF, or b is not what Marshal produced: keep what we have
		}
		if d, ok := tok.(json.Delim); ok && (d == '}' || d == ']') {
			if len(stack) == 0 {
				return b
			}
			stack = stack[:len(stack)-1]
			continue
		}
		cur := root
		if len(stack) > 0 {
			top := &stack[len(stack)-1]
			switch {
			case top.obj && top.wantKey:
				key, _ := tok.(string)
				top.next = top.node.child(key)
				top.wantKey = false
				continue
			case top.obj:
				cur = top.next
				top.wantKey = true
			default:
				cur = top.node.child("")
			}
		}
		switch v := tok.(type) {
		case json.Delim:
			stack = append(stack, frame{node: cur, obj: v == '{', wantKey: v == '{'})
		case string:
			if cur == nil || !cur.leaf {
				continue
			}
			end := int(dec.InputOffset())
			start := end - len(v) - 2
			if start < 0 || b[start] != '"' || b[end-1] != '"' || string(b[start+1:end-1]) != v {
				continue // escaped text: not a time.Time encoding
			}
			t, perr := time.Parse(time.RFC3339Nano, v)
			if perr != nil {
				continue
			}
			if out := conformTime(t).Format(time.RFC3339Nano); out != v {
				edits = append(edits, timeEdit{start: start + 1, end: end - 1, repl: out})
			}
		}
	}
	if len(edits) == 0 {
		return b
	}
	out := make([]byte, 0, len(b))
	last := 0
	for _, e := range edits {
		out = append(out, b[last:e.start]...)
		out = append(out, e.repl...)
		last = e.end
	}
	return append(out, b[last:]...)
}
