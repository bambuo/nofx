package grid

import (
	"testing"

	"github.com/shopspring/decimal"
	tradingdomain "nofx/domain/trading"
)

func TestLevelLifecycle(t *testing.T) {
	steps := []struct {
		event Event
		want  LevelState
	}{
		{EventReserve, LevelSubmitting},
		{EventSubmissionUnknown, LevelPendingConfirmation},
		{EventConfirmationObserved, LevelPending},
		{EventFillObserved, LevelFilled},
		{EventStopTriggered, LevelStopped},
		{EventReset, LevelEmpty},
	}
	state := LevelEmpty
	for _, step := range steps {
		next, err := Transition(state, step.event)
		if err != nil || next != step.want {
			t.Fatalf("%s --%s--> %s, %v; want %s", state, step.event, next, err, step.want)
		}
		state = next
	}
	if _, err := Transition(LevelEmpty, EventFillObserved); err == nil {
		t.Fatal("expected fill without a working entry to fail")
	}
	if stopped, err := Transition(LevelPending, EventStopTriggered); err != nil || stopped != LevelStopped {
		t.Fatalf("partially filled pending level should stop: %s, %v", stopped, err)
	}
}

func TestApplyOrderReportPreservesAmbiguityAndPartialFill(t *testing.T) {
	qty, _ := tradingdomain.NewQuantity(decimal.RequireFromString("0.3"))
	cases := []struct {
		current LevelState
		report  tradingdomain.OrderReport
		want    LevelState
	}{
		{LevelSubmitting, tradingdomain.OrderReport{State: tradingdomain.OrderUnknown}, LevelSubmitting},
		{LevelSubmitting, tradingdomain.OrderReport{State: tradingdomain.OrderPendingConfirmation}, LevelPendingConfirmation},
		{LevelPendingConfirmation, tradingdomain.OrderReport{State: tradingdomain.OrderOpen}, LevelPending},
		{LevelPending, tradingdomain.OrderReport{State: tradingdomain.OrderPartiallyFilled}, LevelPending},
		{LevelPending, tradingdomain.OrderReport{State: tradingdomain.OrderCanceled, FilledQuantity: qty}, LevelFilled},
		{LevelPending, tradingdomain.OrderReport{State: tradingdomain.OrderCanceled}, LevelEmpty},
		{LevelPending, tradingdomain.OrderReport{State: tradingdomain.OrderFilled}, LevelFilled},
	}
	for _, tc := range cases {
		got, err := ApplyOrderReport(tc.current, tc.report)
		if err != nil || got != tc.want {
			t.Errorf("ApplyOrderReport(%s, %s fill=%t) = %s, %v; want %s", tc.current, tc.report.State, tc.report.HasFill(), got, err, tc.want)
		}
	}
}
