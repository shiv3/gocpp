package dispatcher

import (
	"errors"
	"sync"

	"github.com/shiv3/gocpp/core/ocppj"
)

// Inbound CALL/SEND scheduling. There is no dispatcher goroutine: the reader
// starts a handler goroutine itself when a slot is free and otherwise parks the
// frame in a small bounded queue that finishing handlers drain.
//
// Everything is guarded by inMu: inQ (allocated on first use, dropped when it
// empties), running (handler goroutines in flight, at most maxHandlers),
// gateOpen (false between HoldInbound and ReleaseInbound) and inSpace (closed to
// wake the reader that waits for room). No I/O and no other lock is taken under
// inMu.
//
// Invariants, true whenever inMu is free:
//   - len(inQ) <= InboundQueueSize;
//   - running <= maxHandlers;
//   - gateOpen && len(inQ) > 0 implies running == maxHandlers, so every queued
//     frame has a running loop that will pop it (no lost wake-up, work
//     conserving);
//   - frames start in arrival order: a frame bypasses the queue only when the
//     queue is empty.
//
// The reader waits only when the queue is full (or, with a zero-size queue,
// when all handler slots are busy). That is the back-pressure; below it
// CALLRESULTs and pongs keep being read and resolved.

// inboundSched is the scheduling state guarded by inMu (see above).
type inboundSched struct {
	inMu        sync.Mutex
	inQ         []ocppj.Frame
	running     int
	gateOpen    bool
	inSpace     chan struct{}
	maxHandlers int
	// inIDs holds the message ids of inbound CALLs being handled (queued or
	// running) when Config.RejectDuplicateInboundCalls is set; nil otherwise.
	inIDs map[string]struct{}
}

// HoldInbound makes the connection withhold inbound CALL and SEND handling until
// ReleaseInbound is called. Call it before Start. The server side uses it so no
// handler runs before the connection is registered and its connect callback has
// returned. Connections that never call it dispatch immediately. Held frames wait
// in the inbound queue (InboundQueueSize); the reader keeps resolving
// CALLRESULTs until that queue is full.
func (c *Conn) HoldInbound() {
	c.inMu.Lock()
	c.gateOpen = false
	c.inMu.Unlock()
}

// ReleaseInbound opens the gate armed by HoldInbound and starts handling frames
// that arrived meanwhile. Idempotent; a no-op when the gate was never armed.
func (c *Conn) ReleaseInbound() {
	c.inMu.Lock()
	defer c.inMu.Unlock()
	if c.gateOpen {
		return
	}
	c.gateOpen = true
	for len(c.inQ) > 0 && c.running < c.maxHandlers && c.ctx.Err() == nil {
		c.running++
		go c.handlerLoop(c.popLocked())
	}
	c.wakeReaderLocked()
}

// enqueueInbound hands a CALL/SEND to a handler. It returns false when the
// connection context is done and the reader must stop.
func (c *Conn) enqueueInbound(f ocppj.Frame) bool {
	c.inMu.Lock()
	for {
		if c.ctx.Err() != nil {
			c.inMu.Unlock()
			return false
		}
		if c.gateOpen && len(c.inQ) == 0 && c.running < c.maxHandlers {
			c.running++
			c.inMu.Unlock()
			c.startHandler(f)
			return true
		}
		if len(c.inQ) < c.cfg.InboundQueueSize {
			c.inQ = append(c.inQ, f)
			c.inMu.Unlock()
			return true
		}
		if c.inSpace == nil {
			c.inSpace = make(chan struct{})
		}
		ch := c.inSpace
		c.inMu.Unlock()
		select {
		case <-ch:
		case <-c.ctx.Done():
			return false
		}
		c.inMu.Lock()
	}
}

// handlerLoop runs f and then keeps popping queued frames until none is left or
// the connection ends. It owns one unit of running.
func (c *Conn) handlerLoop(f ocppj.Frame) {
	if c.cfg.DeepHandlerStack || c.cfg.SchemaValidate != nil || c.cfg.SchemaValidateLenient != nil {
		// With validation in the handler path the chain is deep (the validator,
		// the codec, the reply encoder): pre-growing straight to 16 KB saves the
		// repeated stack copies, and the pre-growth also makes the small reserve
		// in runHandler a no-op. Without validation the reserve alone is the
		// cheapest (a 16 KB stack costs more than it saves on the shallow path).
		growDeepStack()
	}
	for {
		c.runHandler(f)
		if d := c.inboundDone; d != nil {
			d(f)
		}
		c.inMu.Lock()
		if len(c.inQ) == 0 || c.ctx.Err() != nil {
			c.inQ = nil
			c.running--
			c.wakeReaderLocked()
			c.inMu.Unlock()
			return
		}
		f = c.popLocked()
		c.inMu.Unlock()
	}
}

// popLocked removes the oldest queued frame and wakes a waiting reader.
func (c *Conn) popLocked() ocppj.Frame {
	f := c.inQ[0]
	c.inQ[0] = ocppj.Frame{}
	c.inQ = c.inQ[1:]
	if len(c.inQ) == 0 {
		c.inQ = nil
	}
	c.wakeReaderLocked()
	return f
}

func (c *Conn) wakeReaderLocked() {
	if c.inSpace != nil {
		close(c.inSpace)
		c.inSpace = nil
	}
}

// dropInbound discards frames that never started (teardown). Running handlers
// finish on their own.
func (c *Conn) dropInbound() {
	c.inMu.Lock()
	c.inQ = nil
	c.wakeReaderLocked()
	c.inMu.Unlock()
}

// claimInboundID records id as being handled. It reports false when a CALL with
// the same id is still queued or running on this connection.
func (c *Conn) claimInboundID(id string) bool {
	c.inMu.Lock()
	defer c.inMu.Unlock()
	if _, busy := c.inIDs[id]; busy {
		return false
	}
	if c.inIDs == nil {
		c.inIDs = make(map[string]struct{})
	}
	c.inIDs[id] = struct{}{}
	return true
}

// releaseInboundID frees id once its CALL was answered (or, when the handler
// could not start, given up), so a later CALL may use it again.
func (c *Conn) releaseInboundID(id string) {
	if !c.cfg.RejectDuplicateInboundCalls {
		return
	}
	c.inMu.Lock()
	delete(c.inIDs, id)
	c.inMu.Unlock()
}

// errDuplicateInboundCall is the cause an ErrorCodeMapper sees for
// ErrorSourceDuplicateMessageID.
var errDuplicateInboundCall = errors.New("a CALL with this message id is already being handled")

// duplicateInboundCall answers a CALL whose message id is still being handled.
// OCPP 2.0.1 Part 4 §4.2.3 names "an existing call with the same unique
// identifier is being handled already" as a reason for a CALLERROR; the handler
// is not run a second time.
func (c *Conn) duplicateInboundCall(frame ocppj.Frame) {
	c.cfg.Logger.WarnContext(c.ctx, "inbound CALL with a message id that is being handled; refused",
		"cp_id", c.id, "action", frame.Action, "msg_id", frame.MsgID)
	def := ocppj.NewCallError(ocppj.ErrorCodeGenericError, errDuplicateInboundCall.Error(), nil)
	if wire, reply := c.pipe.MapBuiltinError(ErrorSourceDuplicateMessageID, frame.Action, errDuplicateInboundCall, def, true); reply {
		c.trySendCallErrorWire(frame.MsgID, wire, def.Description)
	}
}
