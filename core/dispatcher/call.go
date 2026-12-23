package dispatcher

import (
	"context"
	"fmt"
	"time"

	"github.com/shiv3/gocpp/core/ocppj"
)

// DoCall sends an OCPP Call and waits for the matching CallResult or CallError.
// It returns the raw response payload; typed encoding/decoding happens in the
// csms/cp generic wrappers.
//
// With SerializeOutboundCalls (the default) the call first waits its turn for the
// connection's single outstanding-CALL slot; CallTimeout starts only once it
// owns the slot, and the wait is bounded by ctx (and ocppj.ErrQueueFull when too
// many calls already wait). If ctx ends after the CALL was sent, DoCall returns
// ctx's error at once but the slot stays taken until the peer answers or
// CallTimeout elapses: OCPP-J 1.6 §4.1.1 and OCPP 2.0.1 Part 4 §4.1.1 allow the
// next CALL only once the previous one has been responded to or has timed out.
func DoCall(ctx context.Context, c *Conn, action string, reqPayload []byte) ([]byte, error) {
	return c.call(ctx, action, reqPayload, true)
}

// call implements DoCall. With acquire false the caller already owns the slot
// and hands it to call, which releases it (serialized mode only).
func (c *Conn) call(ctx context.Context, action string, reqPayload []byte, acquire bool) (_ []byte, err error) {
	// holdSlot: this call is responsible for releasing the slot. It stays true
	// until the slot is handed to holdSlotUntilAnswered.
	holdSlot := !acquire && c.cfg.SerializeOutboundCalls
	defer func() {
		if holdSlot {
			c.slot.release()
		}
	}()
	if !c.beginCall() {
		return nil, ocppj.ErrGatewayDraining
	}
	defer c.endCall()
	start := time.Now()
	c.cfg.Metrics.CallStarted(action, "outbound")
	defer func() {
		status := "ok"
		if err != nil {
			status = "error"
		}
		c.cfg.Metrics.CallCompleted(action, "outbound", time.Since(start), status)
	}()

	msgID := ocppj.OutboundMessageID(ctx)
	ocppj.NotifyMessageID(ctx, msgID)
	sendPayload, verr := c.pipe.ValidateOutbound(ctx, action, "request", reqPayload)
	if verr != nil {
		return nil, verr
	}
	sendPayload, err = c.pipe.TransformOutbound(action, "request", sendPayload)
	if err != nil {
		return nil, err
	}
	var raw []byte
	if c.cfg.Signer != nil {
		signed, serr := c.cfg.Signer.SignPayload(action, ocppj.Call, sendPayload)
		if serr != nil {
			return nil, fmt.Errorf("sign call: %w", serr)
		}
		raw, err = ocppj.EncodeSignedCall(msgID, action, signed)
	} else {
		raw, err = ocppj.EncodeCall(msgID, action, sendPayload)
	}
	if err != nil {
		return nil, fmt.Errorf("encode call: %w", err)
	}
	if acquire && c.cfg.SerializeOutboundCalls {
		if err := c.acquireSlot(ctx); err != nil {
			return nil, err
		}
		holdSlot = true
	}

	pc := &pendingCall{
		msgID:  msgID,
		action: action,
		respCh: make(chan rawResult, 1),
	}

	// One runtime timer is the call timeout; the final select below already
	// watches the caller's ctx and the connection's.
	pc.cancel = time.AfterFunc(c.cfg.CallTimeout, func() {
		c.pending.resolve(msgID, rawResult{err: ocppj.ErrCallTimeout})
	}).Stop

	c.pending.add(msgID, pc)
	c.cfg.Metrics.PendingDelta(1)
	handedOff := false
	defer func() {
		if handedOff {
			return
		}
		c.pending.remove(msgID)
		c.cfg.Metrics.PendingDelta(-1)
	}()

	if err := c.send(ctx, raw); err != nil {
		return nil, fmt.Errorf("send: %w", err)
	}
	notifySent(ctx)

	select {
	case res := <-pc.respCh:
		if res.err != nil {
			return nil, res.err
		}
		respPayload, herr := c.pipe.ValidateInbound(ctx, action, "response", res.payload)
		if herr != nil {
			c.maybeSendResultError(msgID, action, herr)
			return nil, herr
		}
		return respPayload, nil
	case <-c.ctx.Done():
		return nil, context.Cause(c.ctx)
	case <-ctx.Done():
		if holdSlot && c.holdSlotUntilAnswered(pc) {
			holdSlot, handedOff = false, true
		}
		return nil, ctx.Err()
	}
}

// holdSlotUntilAnswered keeps the outstanding-CALL slot and the pending entry
// of a sent CALL whose caller has given up, until the peer answers (the answer
// is dropped), CallTimeout fires or the connection ends; then it cleans up and
// releases the slot. It reports false, doing nothing, when the connection is
// already closing (the caller then cleans up itself).
func (c *Conn) holdSlotUntilAnswered(pc *pendingCall) bool {
	return c.goBG(func() {
		select {
		case <-pc.respCh:
		case <-c.ctx.Done():
		}
		c.pending.remove(pc.msgID)
		c.cfg.Metrics.PendingDelta(-1)
		c.slot.release()
	})
}

// maybeSendResultError notifies the peer that the CALLRESULT it sent could not
// be processed, by emitting a CALLRESULTERROR (OCPP 2.1 only). On older versions
// there is no such message type, so the failure stays local.
func (c *Conn) maybeSendResultError(msgID, action string, cause error) {
	if c.version != ocppj.V21 {
		if c.cfg.AnswerInvalidResponse {
			def := ocppj.NewCallError(SchemaErrorCode(cause), cause.Error(), nil)
			if wire, reply := c.pipe.MapBuiltinError(ErrorSourceSchema, action, cause, def, true); reply {
				c.trySendCallErrorWire(msgID, wire, def.Description)
			}
		}
		return
	}
	c.sendCallResultError(msgID, ocppj.WrapCallError(ocppj.ErrorCodeFormatViolation, cause, nil))
}

type sentHookKey struct{}

// WithSentHook returns a context that makes DoCall (and the csms/cp wrappers
// built on it) invoke fn once, on the calling goroutine, right after the CALL
// frame has been written to the socket. A call that fails before fn ran was
// never sent and is safe to retry; one that fails after may have been executed
// by the peer. The gateway uses it to report that distinction to the processing
// tier.
//
// Experimental: this API may change before v1.0.
func WithSentHook(ctx context.Context, fn func()) context.Context {
	return context.WithValue(ctx, sentHookKey{}, fn)
}

func notifySent(ctx context.Context) {
	if fn, _ := ctx.Value(sentHookKey{}).(func()); fn != nil {
		fn()
	}
}
