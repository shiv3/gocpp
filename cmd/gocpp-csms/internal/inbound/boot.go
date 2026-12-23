package inbound

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/shiv3/gocpp/core/observability"
	"github.com/shiv3/gocpp/core/ocppj"
)

// bootState is the registration state of one charge point listed in
// Options.BootStatuses.
type bootState struct {
	// answered counts the BootNotifications answered with the configured
	// status.
	answered int
	// status is the last answer that was not Accepted (Pending or Rejected),
	// "" once Accepted.
	status string
	// allowed are the actions the CSMS triggered while Pending
	// (TriggerMessage, GetBaseReport, GetReport), cleared by the next boot.
	allowed map[string]bool
}

// bootStatus is the BootNotification status answered to cpID: the configured
// Pending or Rejected (for the first Boots boots, or always), else Accepted.
func (h *Handler) bootStatus(cpID string) string {
	b, ok := h.opts.BootStatuses[cpID]
	if !ok {
		return "Accepted"
	}
	h.bootMu.Lock()
	defer h.bootMu.Unlock()
	st := h.boot[cpID]
	if st == nil {
		st = &bootState{}
		h.boot[cpID] = st
	}
	st.allowed = nil
	if b.Boots > 0 && st.answered >= b.Boots {
		st.status = ""
		return "Accepted"
	}
	st.answered++
	st.status = b.Status
	return b.Status
}

// bootGate is the CALLERROR for a 2.x CALL other than BootNotification from a
// charge point last answered Pending or Rejected: SecurityError (2.0.1
// B02.FR.09, B03.FR.07), except, while Pending, a message the CSMS triggered.
// 1.6 defines no Central System answer for this case and is not gated.
func (h *Handler) bootGate(call Call) error {
	if len(h.opts.BootStatuses) == 0 || call.Send || call.Version == ocppj.V16 || call.Action == "BootNotification" {
		return nil
	}
	h.bootMu.Lock()
	defer h.bootMu.Unlock()
	st := h.boot[call.CPID]
	if st == nil || st.status == "" || (st.status == "Pending" && st.allowed[call.Action]) {
		return nil
	}
	return ocppj.NewCallError(ocppj.ErrorCodeSecurityError, fmt.Sprintf("%s before the BootNotification was accepted (status %s)", call.Action, st.status), nil)
}

// triggeredAction maps a TriggerMessage requestedMessage of 2.0.1 / 2.1 to
// the action the charge point then sends ("" for CustomTrigger).
func triggeredAction(requested string) string {
	switch requested {
	case "SignChargingStationCertificate", "SignV2GCertificate", "SignV2G20Certificate", "SignCombinedCertificate":
		return "SignCertificate"
	case "CustomTrigger":
		return ""
	default:
		return requested
	}
}

// ObserveBootFrames is a frame observer that notes, for a charge point
// answered Pending, the messages the CSMS triggers with TriggerMessage
// (requestedMessage) and GetBaseReport / GetReport (NotifyReport), so the
// charge point may send them before it is accepted (B02.FR.09).
func (h *Handler) ObserveBootFrames(_ context.Context, ev observability.FrameEvent) {
	if ev.Direction != observability.FrameOut || ev.Type != ocppj.Call || ev.Err != nil || ev.Version == ocppj.V16 {
		return
	}
	var action string
	switch ev.Action {
	case "GetBaseReport", "GetReport":
		action = "NotifyReport"
	case "TriggerMessage":
		var frame []json.RawMessage
		var req struct {
			RequestedMessage string `json:"requestedMessage"`
		}
		if json.Unmarshal(ev.Raw, &frame) != nil || len(frame) < 4 || json.Unmarshal(frame[3], &req) != nil {
			return
		}
		action = triggeredAction(req.RequestedMessage)
	}
	if action == "" {
		return
	}
	h.bootMu.Lock()
	defer h.bootMu.Unlock()
	if st := h.boot[ev.CPID]; st != nil && st.status == "Pending" {
		if st.allowed == nil {
			st.allowed = map[string]bool{}
		}
		st.allowed[action] = true
	}
}
