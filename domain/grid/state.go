// Package grid defines the deterministic lifecycle of a grid level and its
// mapping from canonical order reports. It has no exchange/network dependencies.
package grid

import (
	"fmt"

	tradingdomain "nofx/domain/trading"
)

type LevelState string

const (
	LevelEmpty               LevelState = "empty"
	LevelSubmitting          LevelState = "submitting"
	LevelPendingConfirmation LevelState = "pending_confirmation"
	LevelPending             LevelState = "pending"
	LevelFilled              LevelState = "filled"
	LevelStopped             LevelState = "stopped"
)

func (s LevelState) Valid() bool {
	switch s {
	case LevelEmpty, LevelSubmitting, LevelPendingConfirmation, LevelPending, LevelFilled, LevelStopped:
		return true
	default:
		return false
	}
}

func (s LevelState) HasWorkingEntry() bool {
	return s == LevelSubmitting || s == LevelPendingConfirmation || s == LevelPending
}

func (s LevelState) CanReserveEntry() bool {
	return s == LevelEmpty || s == LevelStopped
}

type Side string

const (
	SideBuy  Side = "buy"
	SideSell Side = "sell"
)

func ParseSide(value string) Side {
	switch value {
	case string(SideSell), "SELL", "short":
		return SideSell
	default:
		return SideBuy
	}
}

type Event string

const (
	EventReserve              Event = "reserve"
	EventSubmissionReject     Event = "submission_rejected"
	EventSubmissionUnknown    Event = "submission_unknown"
	EventSubmissionAccepted   Event = "submission_accepted"
	EventConfirmationObserved Event = "confirmation_observed"
	EventFillObserved         Event = "fill_observed"
	EventOrderCanceled        Event = "order_canceled"
	EventStopTriggered        Event = "stop_triggered"
	EventReset                Event = "reset"
)

// Transition is the only allowed level lifecycle:
//
//	empty/stopped -> submitting -> pending_confirmation -> pending -> filled -> stopped -> empty
//
// A rejected submission restores empty; a canceled order returns to empty unless
// it already produced a fill, in which case it becomes filled.
func Transition(current LevelState, event Event) (LevelState, error) {
	if current == "" {
		current = LevelEmpty
	}
	if !current.Valid() {
		return "", fmt.Errorf("invalid grid level state %q", current)
	}
	switch event {
	case EventReserve:
		if current.CanReserveEntry() {
			return LevelSubmitting, nil
		}
	case EventSubmissionReject:
		if current == LevelSubmitting || current == LevelPendingConfirmation {
			return LevelEmpty, nil
		}
	case EventSubmissionUnknown:
		if current == LevelSubmitting {
			return LevelPendingConfirmation, nil
		}
	case EventSubmissionAccepted:
		if current == LevelSubmitting {
			return LevelPending, nil
		}
	case EventConfirmationObserved:
		if current == LevelPendingConfirmation || current == LevelPending {
			return LevelPending, nil
		}
	case EventFillObserved:
		if current.HasWorkingEntry() || current == LevelFilled {
			return LevelFilled, nil
		}
	case EventOrderCanceled:
		if current.HasWorkingEntry() {
			return LevelEmpty, nil
		}
	case EventStopTriggered:
		if current == LevelFilled || current == LevelPending {
			return LevelStopped, nil
		}
	case EventReset:
		if current == LevelStopped || current == LevelEmpty {
			return LevelEmpty, nil
		}
	default:
		return "", fmt.Errorf("unknown grid level event %q", event)
	}
	return "", fmt.Errorf("invalid grid transition %s --%s--> ?", current, event)
}

// ApplyOrderReport reduces a cumulative order snapshot into a level state while
// preserving reservation on unknown acknowledgements and recording partial
// terminal fills as filled exposure.
func ApplyOrderReport(current LevelState, report tradingdomain.OrderReport) (LevelState, error) {
	if current == "" {
		current = LevelEmpty
	}
	if !current.Valid() {
		return "", fmt.Errorf("invalid grid level state %q", current)
	}
	if current == LevelStopped {
		return current, nil
	}
	switch report.State {
	case tradingdomain.OrderUnknown:
		if current == LevelSubmitting || current == LevelPendingConfirmation || current == LevelPending {
			return current, nil
		}
		return LevelPendingConfirmation, nil
	case tradingdomain.OrderPendingConfirmation, tradingdomain.OrderSubmitted:
		if current == LevelSubmitting || current == LevelPendingConfirmation {
			return LevelPendingConfirmation, nil
		}
		if current == LevelPending {
			return LevelPending, nil
		}
	case tradingdomain.OrderOpen, tradingdomain.OrderPartiallyFilled:
		if current.HasWorkingEntry() {
			return LevelPending, nil
		}
	case tradingdomain.OrderFilled:
		if current.HasWorkingEntry() || report.HasFill() {
			return LevelFilled, nil
		}
	case tradingdomain.OrderCanceled, tradingdomain.OrderExpired, tradingdomain.OrderRejected:
		if report.HasFill() {
			return LevelFilled, nil
		}
		if current.HasWorkingEntry() {
			return LevelEmpty, nil
		}
	}
	return "", fmt.Errorf("cannot apply order state %s with fill=%t to grid level %s", report.State, report.HasFill(), current)
}
