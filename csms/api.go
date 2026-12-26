package csms

import (
	"context"
	"fmt"
	"github.com/shiv3/gocpp/core/codec"

	"github.com/shiv3/gocpp/core/dispatcher"
	"github.com/shiv3/gocpp/core/ocppj"
)

// On registers a typed handler for an inbound message (sent by the charge point).
//
// The handler serves every protocol version. A server that accepts several
// versions with same-named actions (BootNotification exists in 1.6, 2.0.1 and
// 2.1 with different payloads) registers each version's handler with
// OnVersion; On then acts as the default for versions without their own.
func On[Req, Resp any](s *Server, m ocppj.Message[Req, Resp], h func(ctx context.Context, c *Conn, req Req) (Resp, error)) error {
	return on(s, "", m, h)
}

// OnVersion registers a typed handler for an inbound message on connections
// that negotiated protocol version v (ocppj.V16, ocppj.V201, ocppj.V21) only.
// Handlers registered for the same action under different versions coexist, so
// one Server can serve 1.6 and 2.0.1 charge points. Dispatch order for a
// connection of version v: the OnVersion handler for (v, action), then the
// version-agnostic On handler, then OnAny.
func OnVersion[Req, Resp any](s *Server, v ocppj.Version, m ocppj.Message[Req, Resp], h func(ctx context.Context, c *Conn, req Req) (Resp, error)) error {
	return on(s, v, m, h)
}

func on[Req, Resp any](s *Server, v ocppj.Version, m ocppj.Message[Req, Resp], h func(ctx context.Context, c *Conn, req Req) (Resp, error)) error {
	if err := dispatcher.CheckDirection(dispatcher.RoleCSMS, dispatcher.OpHandle, m.Direction); err != nil {
		return err
	}
	typed := func(ctx context.Context, c *Conn, payload []byte) ([]byte, error) {
		var req Req
		if err := codec.Unmarshal(payload, &req); err != nil {
			return nil, dispatcher.NewDecodeError(err)
		}
		resp, err := h(ctx, c, req)
		if err != nil {
			return nil, err
		}
		return codec.MarshalWire(resp)
	}
	// The same closure is kept in a table typed on *Conn so that a processing
	// tier behind a gateway can run it with a Conn that is not backed by a
	// dispatcher.Conn (see Server.handler).
	wrapped := func(ctx context.Context, dc *dispatcher.Conn, payload []byte) ([]byte, error) {
		return typed(ctx, &Conn{inner: dc}, payload)
	}
	if v == "" {
		s.handlers.setCall(m.Action, typed)
		s.reg.Register(m.Action, wrapped)
		return nil
	}
	s.handlers.setCallVersion(v, m.Action, typed)
	s.reg.RegisterVersion(v, m.Action, wrapped)
	return nil
}

// OnAny registers a catch-all handler for inbound CALLs: it serves every action
// that has no handler registered with On, and receives the action name and the
// raw JSON payload. Pass nil to remove it. It is for embedders that route
// untyped messages themselves (a compatibility layer, a proxy); typed handlers
// registered with On take precedence (a gateway server forwards every action
// itself and must not use OnAny), and a handler error is mapped like any
// other (return a *dispatcher.RawCallError to choose the CALLERROR sent).
//
// Experimental: this API may change before v1.0.
func OnAny(s *Server, h func(ctx context.Context, c *Conn, action string, payload []byte) ([]byte, error)) {
	if h == nil {
		s.reg.SetFallback(nil)
		return
	}
	s.reg.SetFallback(func(ctx context.Context, dc *dispatcher.Conn, action string, payload []byte) ([]byte, error) {
		return h(ctx, &Conn{inner: dc}, action, payload)
	})
}

// CallRaw sends an action with a raw JSON payload to a connected charge point and
// returns the raw response. Used by tools/tests that operate on untyped messages
// (the typed Call is preferred for application code).
func CallRaw(ctx context.Context, c *Conn, action string, payload []byte) ([]byte, error) {
	return doCall(ctx, c, action, payload)
}

// doCall sends on the local connection, or forwards through the router when c is
// a handle for a charge point held by another instance.
func doCall(ctx context.Context, c *Conn, action string, payload []byte) ([]byte, error) {
	if c.inner == nil && c.gw != nil && c.srv != nil && c.srv.backend != nil {
		return c.srv.callGateway(ctx, c, action, payload)
	}
	if c.inner == nil {
		return c.srv.callRemote(ctx, c.remoteID, action, payload)
	}
	return dispatcher.DoCall(ctx, c.inner, action, payload)
}

// doCallAsync is the asynchronous form of doCall. A remote call has no outbound
// queue on this instance, so it simply runs in its own goroutine.
func doCallAsync(ctx context.Context, c *Conn, action string, payload []byte, cb func([]byte, error)) error {
	if c.inner == nil && c.gw != nil && c.srv != nil && c.srv.backend != nil {
		go func() { cb(c.srv.callGateway(ctx, c, action, payload)) }()
		return nil
	}
	if c.inner == nil {
		go func() { cb(c.srv.callRemote(ctx, c.remoteID, action, payload)) }()
		return nil
	}
	return dispatcher.DoCallAsync(ctx, c.inner, action, payload, cb)
}

// Call sends a typed message to a connected charge point and returns the response.
func Call[Req, Resp any](ctx context.Context, c *Conn, m ocppj.Message[Req, Resp], req Req) (Resp, error) {
	var zero Resp
	if err := dispatcher.CheckDirection(dispatcher.RoleCSMS, dispatcher.OpCall, m.Direction); err != nil {
		return zero, err
	}
	reqPayload, err := codec.MarshalWire(req)
	if err != nil {
		return zero, fmt.Errorf("marshal request: %w", err)
	}
	respPayload, err := doCall(ctx, c, m.Action, reqPayload)
	if err != nil {
		return zero, err
	}
	var resp Resp
	if err := codec.Unmarshal(respPayload, &resp); err != nil {
		return zero, fmt.Errorf("unmarshal response: %w", err)
	}
	return resp, nil
}

// CallAsync sends a typed message to a connected charge point without blocking and
// delivers the typed response (or error) to cb. Calls are queued FIFO and sent one
// outstanding at a time (the default; see WithConcurrentCalls). It returns synchronously only if the call could not be accepted
// (e.g. ocppj.ErrQueueFull, ocppj.ErrConnClosed). See dispatcher.DoCallAsync.
func CallAsync[Req, Resp any](ctx context.Context, c *Conn, m ocppj.Message[Req, Resp], req Req, cb func(Resp, error)) error {
	if err := dispatcher.CheckDirection(dispatcher.RoleCSMS, dispatcher.OpCall, m.Direction); err != nil {
		return err
	}
	reqPayload, err := codec.MarshalWire(req)
	if err != nil {
		return fmt.Errorf("marshal request: %w", err)
	}
	return doCallAsync(ctx, c, m.Action, reqPayload, func(payload []byte, callErr error) {
		var resp Resp
		if callErr != nil {
			cb(resp, callErr)
			return
		}
		if err := codec.Unmarshal(payload, &resp); err != nil {
			cb(resp, fmt.Errorf("unmarshal response: %w", err))
			return
		}
		cb(resp, nil)
	})
}

// CallRawAsync is the untyped form of CallAsync.
func CallRawAsync(ctx context.Context, c *Conn, action string, payload []byte, cb func([]byte, error)) error {
	return doCallAsync(ctx, c, action, payload, cb)
}

// AfterReply schedules fn to run once the CALLRESULT of the CALL handled by ctx
// has been written to the charge point, so follow-up work is ordered after the
// reply: the standard case is sending GetConfiguration after answering
// BootNotification. Call it from inside the handler, before it returns. fn runs
// on its own goroutine (it may block on Call) with the connection context, only
// if the CALLRESULT was written; it returns false, and fn never runs, outside a
// handler of a directly connected charge point (handlers served for a gateway
// are not supported). See dispatcher.AfterReply and docs/ordering.md.
func AfterReply(ctx context.Context, fn func(ctx context.Context)) bool {
	return dispatcher.AfterReply(ctx, fn)
}

// ReplyDone schedules fn to run exactly once when the reply to the CALL handled
// by ctx has been dealt with: written is true if the CALLRESULT was written to
// the charge point, false if a CALLERROR was sent instead, the write failed or
// no reply was sent. Call it from inside the handler, before it returns. fn runs
// on the handler's goroutine, so it must be quick and must not block on a Call
// (AfterReply is for that); it runs on every outcome, also after the connection
// ended. It is how a handler holds back the effects of its work (events for
// other systems) until the peer can have the answer, without losing them when
// there is none. It returns false, and fn never runs, outside a handler of a
// directly connected charge point (handlers served for a gateway are not
// supported). See dispatcher.ReplyDone and docs/ordering.md.
func ReplyDone(ctx context.Context, fn func(written bool)) bool {
	return dispatcher.ReplyDone(ctx, fn)
}
