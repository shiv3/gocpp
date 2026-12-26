package octrace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Redactor replaces idTag / idToken values by stable pseudonyms: the same token
// always maps to the same pseudonym within one Redactor, and the mapping is
// never written anywhere. It covers OCPP 1.6 idTag and parentIdTag, and OCPP 2.x
// idToken.idToken, groupIdToken.idToken and additionalInfo.additionalIdToken,
// anywhere in a payload (lists, nested objects).
type Redactor struct {
	mu   sync.Mutex
	pseu map[string]string
}

// NewRedactor returns an empty Redactor.
func NewRedactor() *Redactor { return &Redactor{pseu: map[string]string{}} }

func (r *Redactor) pseudonym(tok string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.pseu[tok]; ok {
		return p
	}
	p := fmt.Sprintf("TOKEN-%04d", len(r.pseu)+1)
	r.pseu[tok] = p
	return p
}

// Frame returns raw with token values replaced. For a frame that is not a
// parseable array it falls back to replacing the quoted tokens seen so far.
func (r *Redactor) Frame(raw []byte) []byte {
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) != nil {
		return r.textual(raw)
	}
	changed := false
	for i, el := range arr {
		// Only objects can hold tokens; ids, actions and codes stay as sent.
		if t := bytes.TrimSpace(el); len(t) > 0 && t[0] == '{' {
			if n, ch := r.walk(el, ""); ch {
				arr[i], changed = n, true
			}
		}
	}
	if !changed {
		return raw
	}
	var b bytes.Buffer
	b.WriteByte('[')
	for i, el := range arr {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(el)
	}
	b.WriteByte(']')
	return b.Bytes()
}

func (r *Redactor) textual(raw []byte) []byte {
	r.mu.Lock()
	toks := make([]string, 0, len(r.pseu))
	for t := range r.pseu {
		toks = append(toks, t)
	}
	r.mu.Unlock()
	if len(toks) == 0 {
		return raw
	}
	sort.Slice(toks, func(i, j int) bool { return len(toks[i]) > len(toks[j]) })
	s := string(raw)
	for _, t := range toks {
		q, _ := json.Marshal(t)
		p, _ := json.Marshal(r.pseudonym(t))
		s = strings.ReplaceAll(s, string(q), string(p))
	}
	return []byte(s)
}

func isTokenKey(key, parent string) bool {
	switch key {
	case "idTag", "parentIdTag", "additionalIdToken":
		return true
	case "idToken":
		return parent == "idToken" || parent == "groupIdToken"
	}
	return false
}

// walk rewrites raw (any JSON value), keeping key order and untouched values
// byte-for-byte. parent is the key the value hangs under.
func (r *Redactor) walk(raw json.RawMessage, parent string) (json.RawMessage, bool) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 {
		return raw, false
	}
	switch t[0] {
	case '{':
		dec := json.NewDecoder(bytes.NewReader(t))
		if _, err := dec.Token(); err != nil {
			return raw, false
		}
		var b bytes.Buffer
		b.WriteByte('{')
		changed := false
		for first := true; dec.More(); first = false {
			kt, err := dec.Token()
			if err != nil {
				return raw, false
			}
			key, _ := kt.(string)
			var val json.RawMessage
			if dec.Decode(&val) != nil {
				return raw, false
			}
			if isTokenKey(key, parent) {
				var s string
				if json.Unmarshal(val, &s) == nil && s != "" {
					val, _ = json.Marshal(r.pseudonym(s))
					changed = true
				}
			} else if n, ch := r.walk(val, key); ch {
				val, changed = n, true
			}
			if !first {
				b.WriteByte(',')
			}
			kq, _ := json.Marshal(key)
			b.Write(kq)
			b.WriteByte(':')
			b.Write(val)
		}
		b.WriteByte('}')
		if !changed {
			return raw, false
		}
		return b.Bytes(), true
	case '[':
		var els []json.RawMessage
		if json.Unmarshal(t, &els) != nil {
			return raw, false
		}
		changed := false
		for i, el := range els {
			if n, ch := r.walk(el, parent); ch {
				els[i], changed = n, true
			}
		}
		if !changed {
			return raw, false
		}
		var b bytes.Buffer
		b.WriteByte('[')
		for i, el := range els {
			if i > 0 {
				b.WriteByte(',')
			}
			b.Write(el)
		}
		b.WriteByte(']')
		return b.Bytes(), true
	}
	return raw, false
}
