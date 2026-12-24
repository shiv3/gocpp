package dispatcher

import "github.com/shiv3/gocpp/core/ocppj"

// drainBit marks Conn.calls as draining.
const drainBit = int64(1) << 62

// beginCall registers an outbound call. It fails once the connection is
// draining, before anything was written.
func (c *Conn) beginCall() bool {
	if c.calls.Add(1)&drainBit != 0 {
		c.calls.Add(-1)
		return false
	}
	return true
}

func (c *Conn) endCall() { c.calls.Add(-1) }

// Draining reports whether the connection stopped accepting new outbound calls
// because a drain began (TryDrain or ForceDrain).
//
// Experimental: this API may change before v1.0.
func (c *Conn) Draining() bool { return c.calls.Load()&drainBit != 0 }

// Quiesce stops the connection from starting new outbound calls (they fail with
// ocppj.ErrGatewayDraining before anything is written) without closing it, so
// calls already started can finish. Call TryDrain afterwards to close it once
// it is idle.
//
// Experimental: this API may change before v1.0.
func (c *Conn) Quiesce() { c.calls.Or(drainBit) }

// Unquiesce undoes Quiesce: the connection accepts new outbound calls again. Use
// it when a drain that quiesced the connection ends without closing it. It has no
// effect on a connection TryDrain or ForceDrain has already closed.
//
// Experimental: this API may change before v1.0.
func (c *Conn) Unquiesce() {
	if c.Context().Err() != nil {
		return
	}
	c.calls.And(^drainBit)
}

// TryDrain closes the connection for a drain if it is idle: no inbound handler
// running or queued, no outbound call queued, in flight or awaiting a reply. It
// is atomic with respect to new outbound calls, which from then on fail with
// ocppj.ErrGatewayDraining before anything is written. On success the close
// frame (1012, service restart) is sent in the background and TryDrain reports
// true; a busy connection is left untouched and TryDrain reports false. A frame
// the charge point sends at the same moment may still be lost, as with any
// disconnect.
//
// Experimental: this API may change before v1.0.
func (c *Conn) TryDrain() bool {
	c.inMu.Lock()
	busy := c.running > 0 || len(c.inQ) > 0
	c.inMu.Unlock()
	if busy {
		return false
	}
	c.slot.mu.Lock()
	queued := len(c.slot.q)
	c.slot.mu.Unlock()
	if queued > 0 {
		return false
	}
	// Idle means no call counted besides the drain bit itself; swap to exactly
	// the bit so that no call can slip in between the check and the close.
	for {
		v := c.calls.Load()
		if v&^drainBit != 0 {
			return false
		}
		if c.calls.CompareAndSwap(v, drainBit) {
			break
		}
	}
	c.Abort(ocppj.ErrGatewayDraining)
	return true
}

// ForceDrain closes the connection for a drain whatever it is doing, at the end
// of the drain window. Calls in flight fail with ocppj.ErrDrainTimeout, which
// (unlike ErrGatewayDraining) does not prove they were not executed.
//
// Experimental: this API may change before v1.0.
func (c *Conn) ForceDrain() {
	c.calls.Or(drainBit)
	c.Abort(ocppj.ErrDrainTimeout)
}
