package dispatcher

import (
	"context"
	"sync"
)

type afterReplyKey struct{}

// afterReply collects the callbacks one inbound CALL's handler scheduled with
// AfterReply. It is created for every handled CALL and is only locked when a
// handler uses it.
type afterReply struct {
	mu     sync.Mutex
	fns    []func(ctx context.Context)
	done   []func(written bool)
	closed bool // the reply has been attempted; later registrations are refused
}

// AfterReply schedules fn to run once the CALLRESULT of the inbound CALL that
// ctx belongs to has been written to the socket. It is how a handler orders
// follow-up work after its own reply, for example a GetConfiguration CALL that a
// charge point must only receive after the BootNotification CALLRESULT:
//
//	csms.On(srv, profiles.BootNotification, func(ctx context.Context, c *csms.Conn, req Req) (Resp, error) {
//		csms.AfterReply(ctx, func(ctx context.Context) {
//			_, _ = csms.Call(ctx, c, profiles.GetConfiguration, messages.GetConfigurationRequest{})
//		})
//		return Resp{Status: "Accepted"}, nil
//	})
//
// Callbacks run in registration order on one new goroutine per reply, so they
// never hold up the connection's handler slots and may block on a Call. ctx is
// the connection context: it carries the connection's values and is cancelled
// when the connection goes away. A callback panic is recovered and logged.
//
// fn does not run when the handler fails (a CALLERROR is sent instead), when
// the CALLRESULT cannot be written (the connection is closing), or when the
// connection ends first. AfterReply returns false, and fn never runs, when ctx
// is not the context of a handler running on a connection of this process, or
// when the reply was already sent (call it before the handler returns).
func AfterReply(ctx context.Context, fn func(ctx context.Context)) bool {
	ar, ok := ctx.Value(afterReplyKey{}).(*afterReply)
	if !ok || fn == nil {
		return false
	}
	ar.mu.Lock()
	defer ar.mu.Unlock()
	if ar.closed {
		return false
	}
	ar.fns = append(ar.fns, fn)
	return true
}

// ReplyDone schedules fn to run exactly once when the reply to the inbound CALL
// that ctx belongs to has been dealt with, whatever the outcome: written is
// true if the CALLRESULT was written to the socket (the write returned and the
// frame observer has seen it), and false if the handler failed and a CALLERROR
// was sent instead, the write failed, or no reply was sent.
//
// It is the hook for work that must become visible only after the peer can have
// the answer, and must happen even when there is no answer: publishing the
// events a handler caused, ending a unit of work that was counted when the
// handler began. Unlike AfterReply it runs on every outcome, also when the
// connection has already ended, and it runs on the handler's goroutine right
// after the reply attempt, so it must be quick and must not block on a Call
// (use AfterReply for that). Callbacks run in registration order; a panic is
// recovered and logged.
//
// ReplyDone returns false, and fn never runs, when ctx is not the context of a
// handler running on a connection of this process (handlers served through a
// gateway link are not supported) or when the reply was already dealt with.
func ReplyDone(ctx context.Context, fn func(written bool)) bool {
	ar, ok := ctx.Value(afterReplyKey{}).(*afterReply)
	if !ok || fn == nil {
		return false
	}
	ar.mu.Lock()
	defer ar.mu.Unlock()
	if ar.closed {
		return false
	}
	ar.done = append(ar.done, fn)
	return true
}

// finish closes ar and returns the AfterReply callbacks to run (nil when there
// are none or ok is false) and the ReplyDone callbacks.
func (ar *afterReply) finish(ok bool) (fns []func(ctx context.Context), done []func(written bool)) {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	ar.closed = true
	if !ok {
		ar.fns = nil
	}
	return ar.fns, ar.done
}

// runReplyDone runs the ReplyDone callbacks in order.
func (c *Conn) runReplyDone(done []func(written bool), written bool) {
	for _, fn := range done {
		c.runReplyDoneFn(fn, written)
	}
}

func (c *Conn) runReplyDoneFn(fn func(written bool), written bool) {
	defer func() {
		if r := recover(); r != nil {
			c.cfg.Logger.ErrorContext(c.ctx, "reply-done callback panic recovered", "cp_id", c.id, "panic", r)
		}
	}()
	fn(written)
}

// runAfterReply runs fns in order on a new goroutine.
func (c *Conn) runAfterReply(fns []func(ctx context.Context)) {
	go func() {
		for _, fn := range fns {
			if c.ctx.Err() != nil {
				return
			}
			c.runAfterReplyFn(fn)
		}
	}()
}

func (c *Conn) runAfterReplyFn(fn func(ctx context.Context)) {
	defer func() {
		if r := recover(); r != nil {
			c.cfg.Logger.ErrorContext(c.ctx, "after-reply callback panic recovered", "cp_id", c.id, "panic", r)
		}
	}()
	fn(c.ctx)
}
