package dispatcher

import (
	"bytes"
	"encoding/json"
	"strconv"
	"testing"
	"unicode/utf8"
)

// FuzzScanCorruptPrefix checks the strict prefix scan used to answer frames
// that are not valid JSON against encoding/json:
//   - a type or id the scan reports is what a JSON decoder reads from the same
//     frame once it is completed (the frame cut after the id and closed);
//   - a frame built from a small type and an id needing no escape is read back
//     exactly, whatever garbage follows.
func FuzzScanCorruptPrefix(f *testing.F) {
	for _, s := range []string{
		`[2,"a","Heartbeat",{}]`, "\t[ 2 ,\n\"idé\"", `[2,"a\u0041"`, `[2.5,"a"`, `[02,"a"`,
		`[12345,"a"`, `[3,"x"`, `[2,"a`, `[2 "a"`, `[ 2, "", 1`, "[2,\"\xff\"", `[-2,"a"`, `[2e0,"a"`,
	} {
		f.Add([]byte(s), uint16(2), "id", []byte(`,"A",{`))
	}
	f.Fuzz(func(t *testing.T, raw []byte, typ uint16, id string, tail []byte) {
		p := scanCorruptPrefix(raw)
		if p.idKnown && !p.typeKnown {
			t.Fatalf("%q: id known without type: %+v", raw, p)
		}
		if p.idKnown {
			if !utf8.ValidString(p.msgID) {
				t.Fatalf("%q: id %q is not UTF-8", raw, p.msgID)
			}
			// Cut the frame after the id and close the array: it is now valid
			// JSON whose first two elements must be what the scan reported.
			end := bytes.Index(raw, []byte(`"`+p.msgID+`"`)) + len(p.msgID) + 2
			var arr []json.RawMessage
			if err := json.Unmarshal(append(append([]byte(nil), raw[:end]...), ']'), &arr); err == nil && len(arr) == 2 {
				var n json.Number
				var s string
				if json.Unmarshal(arr[0], &n) == nil && json.Unmarshal(arr[1], &s) == nil {
					if n.String() != strconv.Itoa(p.msgType) || s != p.msgID {
						t.Fatalf("%q: scan %+v, JSON reads %s, %q", raw, p, n, s)
					}
				}
			}
		}

		// Constructive: a frame starting with a known type and an escape-free id.
		typ %= 10000
		enc, err := json.Marshal(id)
		if err != nil || string(enc) != `"`+id+`"` {
			return // the id needs an escape (or is not UTF-8): never read
		}
		frame := append([]byte("["+strconv.Itoa(int(typ))+","+string(enc)), tail...)
		q := scanCorruptPrefix(frame)
		if !q.typeKnown || q.msgType != int(typ) || !q.idKnown || q.msgID != id {
			t.Fatalf("%q: scan %+v, want type %d id %q", frame, q, typ, id)
		}
	})
}
