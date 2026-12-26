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
	start := c.outboundStarted(action)
	defer func() { c.outboundCompleted(action, start, err) }()

	msgID := ocppj.OutboundMessageID(ctx)
	ocppj.NotifyMessageID(ctx, msgID)
	sendPayload, err := c.prepareOutbound(ctx, action, reqPayload)
	if err != nil {
		return nil, err
	}
	raw, err := c.encodeOutbound(ocppj.Call, msgID, action, sendPayload)
	if err != nil {
		return nil, err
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
	pc.cancel = c.clk.AfterFunc(c.cfg.CallTimeout, func() {
		c.pending.resolve(msgID, rawResult{err: ocppj.ErrCallTimeout})
	}).Stop

	if !c.pending.add(msgID, pc) {
		pc.cancel()
		return nil, fmt.Errorf("call %s: %w", msgID, ocppj.ErrDuplicateMessageID)
	}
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
			def := ocppj.NewCallError(SchemaErrorCode(cause), schemaDescription(cause), nil)
			if wire, reply := c.pipe.MapBuiltinError(ErrorSourceSchema, action, cause, def, true); reply {
				c.trySendCallErrorWire(msgID, wire, def.Description)
			}
		}
		return
	}
	ce := ocppj.WrapCallError(ocppj.ErrorCodeFormatViolation, cause, nil)
	ce.Description = schemaDescription(cause)
	c.sendCallResultError(msgID, ce)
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

// outboundStarted records the start of an outbound call or send in the metrics
// and returns the start time for outboundCompleted.
func (c *Conn) outboundStarted(action string) time.Time {
	c.cfg.Metrics.CallStarted(action, "outbound")
	return time.Now()
}

// outboundCompleted records the completion of an outbound call or send. It is
// called from a deferred closure over the named error result (a closure that
// escapes would add heap allocations to the call path).
func (c *Conn) outboundCompleted(action string, start time.Time, err error) {
	status := "ok"
	if err != nil {
		status = "error"
	}
	c.cfg.Metrics.CallCompleted(action, "outbound", time.Since(start), status)
}

// prepareOutbound validates an outbound request payload against its schema and
// applies the outbound transform, in that order.
func (c *Conn) prepareOutbound(ctx context.Context, action string, reqPayload []byte) ([]byte, error) {
	sendPayload, err := c.pipe.ValidateOutbound(ctx, action, "request", reqPayload)
	if err != nil {
		return nil, err
	}
	return c.pipe.TransformOutbound(action, "request", sendPayload)
}

// encodeOutbound frames a CALL or SEND (msgType ocppj.Call or ocppj.Send),
// signing the payload first when a Signer is configured.
func (c *Conn) encodeOutbound(msgType ocppj.MessageType, msgID, action string, payload []byte) ([]byte, error) {
	name := "call"
	encode, encodeSigned := ocppj.EncodeCall, ocppj.EncodeSignedCall
	if msgType == ocppj.Send {
		name = "send"
		encode, encodeSigned = ocppj.EncodeSend, ocppj.EncodeSignedSend
	}
	var (
		raw []byte
		err error
	)
	if c.cfg.Signer != nil {
		signed, serr := c.cfg.Signer.SignPayload(action, msgType, payload)
		if serr != nil {
			return nil, fmt.Errorf("sign %s: %w", name, serr)
		}
		raw, err = encodeSigned(msgID, action, signed)
	} else {
		raw, err = encode(msgID, action, payload)
	}
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", name, err)
	}
	return raw, nil
}

// AwaitAnswers waits until no outbound CALL of the connection is waiting for its
// answer, the connection has ended, or limit has elapsed, and reports whether no
// CALL is left waiting. A caller that is about to end the connection on purpose
// (a replacement by a newer connection of the same charge point) uses it to let
// answers that have already arrived on the socket be processed first. The wait
// is bounded by limit whatever the peer does.
func (c *Conn) AwaitAnswers(limit time.Duration) bool {
	if c.pending.len() == 0 {
		return true
	}
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return c.pending.len() == 0
		case <-deadline.C:
			return c.pending.len() == 0
		case <-tick.C:
			if c.pending.len() == 0 {
				return true
			}
		}
	}
}
