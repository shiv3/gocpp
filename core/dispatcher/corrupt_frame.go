package dispatcher

import (
	"unicode/utf8"

	"github.com/shiv3/gocpp/core/ocppj"
)

// corruptFrameDescription is the CALLERROR text for a data frame that is not
// valid JSON. It never carries the frame or the decoder's message (which can
// quote input): OCPP 2.0.1 Part 4 §4.2.3 forbids putting syntactically invalid
// JSON into a CALLERROR.
const corruptFrameDescription = "frame is not valid JSON"

// corruptFrameUnknownID is the message id of a CALLERROR answering a frame whose
// message id cannot be read (OCPP 2.0.1 Part 4 §4.2.3).
const corruptFrameUnknownID = "-1"

// corruptPrefix is what a strict scan of the first bytes of an invalid-JSON frame
// shows.
type corruptPrefix struct {
	// msgType is the integer MessageTypeId; valid only when typeKnown.
	msgType   int
	typeKnown bool
	// msgID is the message id; valid only when idKnown.
	msgID   string
	idKnown bool
}

// scanCorruptPrefix reads `ws [ ws <int> ws , ws "<id>"` from the start of raw. The
// id must be a string without backslash escapes or control characters, closed by a
// quote, and valid UTF-8; anything else leaves idKnown false. It runs only for a
// frame that already failed to parse, never on the hot path.
func scanCorruptPrefix(raw []byte) corruptPrefix {
	var p corruptPrefix
	i := skipJSONSpace(raw, 0)
	if i >= len(raw) || raw[i] != '[' {
		return p
	}
	i = skipJSONSpace(raw, i+1)
	start := i
	n := 0
	for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' && i-start < 4 {
		n = n*10 + int(raw[i]-'0')
		i++
	}
	if i == start {
		return p
	}
	if i < len(raw) && !isJSONSpaceByte(raw[i]) && raw[i] != ',' {
		return p
	}
	p.msgType, p.typeKnown = n, true
	i = skipJSONSpace(raw, i)
	if i >= len(raw) || raw[i] != ',' {
		return p
	}
	i = skipJSONSpace(raw, i+1)
	if i >= len(raw) || raw[i] != '"' {
		return p
	}
	i++
	start = i
	for i < len(raw) && raw[i] != '"' {
		if raw[i] == '\\' || raw[i] < 0x20 {
			return p
		}
		i++
	}
	if i >= len(raw) || !utf8.Valid(raw[start:i]) {
		return p
	}
	p.msgID, p.idKnown = string(raw[start:i]), true
	return p
}

func isJSONSpaceByte(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }

func skipJSONSpace(b []byte, i int) int {
	for i < len(b) && isJSONSpaceByte(b[i]) {
		i++
	}
	return i
}

// answerCorruptFrame answers a data frame that is not valid JSON (parse stage).
//
//  1. A CALL (type 2) whose message id can be read from the prefix and passes the
//     OCPP-J id limits is answered like a CALL of bad shape: FormationViolation
//     (FormatViolation on 2.x), id echoed, ErrorSourceMalformedFrame.
//  2. Otherwise, on 2.0.1 and 2.1, unless the prefix shows a response, the answer
//     is RpcFrameworkError with message id "-1" (ErrorSourceCorruptFrame).
//  3. On 1.6 without a readable CALL id nothing is sent: OCPP-J 1.6 has no rule
//     for an unreadable id and no RpcFrameworkError.
//
// A frame whose type reads as 3, 4, 5 or 6 is never answered.
func (c *Conn) answerCorruptFrame(msg []byte, perr *ocppj.ProtocolError) {
	p := scanCorruptPrefix(msg)
	if p.typeKnown {
		switch p.msgType {
		case int(ocppj.CallResult), int(ocppj.MessageTypeCallError),
			int(ocppj.MessageTypeCallResultError), int(ocppj.Send):
			return
		}
	}
	if p.typeKnown && p.msgType == int(ocppj.Call) && p.idKnown && messageIDEchoable(p.msgID) {
		def := ocppj.NewCallError(ocppj.ErrorCodeFormationViolation, corruptFrameDescription, nil)
		if wire, reply := c.pipe.MapBuiltinError(ErrorSourceMalformedFrame, "", perr, def, true); reply {
			c.trySendCallErrorWire(p.msgID, wire, def.Description)
		}
		return
	}
	def := ocppj.NewCallError(ocppj.ErrorCodeRPCFrameworkError, corruptFrameDescription, nil)
	if wire, reply := c.pipe.MapBuiltinError(ErrorSourceCorruptFrame, "", perr, def, c.version != ocppj.V16); reply {
		c.trySendCallErrorWire(corruptFrameUnknownID, wire, def.Description)
	}
}

// messageIDEchoable reports whether a message id read from a corrupt frame may
// be echoed: not empty and within the OCPP-J limit, the same rules checkMessageID
// applies to a parsed CALL. A bad id is never echoed whatever MessageIDPolicy says,
// because the frame as a whole is already invalid.
func messageIDEchoable(id string) bool {
	return id != "" && utf8.RuneCountInString(id) <= ocppj.MaxMessageIDLength
}
