package assistant

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCreatePreviewReplacesPendingForSameTarget(t *testing.T) {
	svc, _ := newTestService(t)
	ctx := context.Background()
	first, err := svc.CreatePreview(ctx, "user-1", PreviewInput{
		Kind: ActionStartTrader, TargetKind: "trader", TargetID: "tr-1",
		Summary: "start preview one", RiskNotice: "risk", BodyHash: "",
	})
	if err != nil {
		t.Fatalf("CreatePreview: %v", err)
	}
	second, err := svc.CreatePreview(ctx, "user-1", PreviewInput{
		Kind: ActionStartTrader, TargetKind: "trader", TargetID: "tr-1",
		Summary: "start preview two", RiskNotice: "risk", BodyHash: "",
	})
	if err != nil {
		t.Fatalf("CreatePreview second: %v", err)
	}
	// 旧预览被原子作废，不能再用旧令牌执行。
	if err := svc.ClaimForExecution(ctx, "user-1", first.ID, ClaimExpectation{Kind: ActionStartTrader, TargetID: "tr-1"}); !errors.Is(err, ErrActionNotPending) {
		t.Fatalf("expected old preview rejected, got %v", err)
	}
	if err := svc.ClaimForExecution(ctx, "user-1", second.ID, ClaimExpectation{Kind: ActionStartTrader, TargetID: "tr-1"}); err != nil {
		t.Fatalf("claim newest preview: %v", err)
	}
}

func TestClaimForExecutionValidatesBinding(t *testing.T) {
	svc, _ := newTestService(t)
	ctx := context.Background()
	view, err := svc.CreatePreview(ctx, "user-1", PreviewInput{
		Kind: ActionClosePosition, TargetKind: "trader", TargetID: "tr-9",
		Summary: "close", RiskNotice: "risk", BodyHash: "hash-A",
	})
	if err != nil {
		t.Fatalf("CreatePreview: %v", err)
	}

	if err := svc.ClaimForExecution(ctx, "user-1", "missing", ClaimExpectation{Kind: ActionClosePosition, TargetID: "tr-9"}); !errors.Is(err, ErrActionNotFound) {
		t.Fatalf("missing token: %v", err)
	}
	if err := svc.ClaimForExecution(ctx, "user-1", view.ID, ClaimExpectation{Kind: ActionClosePosition, TargetID: "tr-9", BodyHash: "hash-B"}); !errors.Is(err, ErrActionMismatch) {
		t.Fatalf("body hash mismatch: %v", err)
	}
	if err := svc.ClaimForExecution(ctx, "user-1", view.ID, ClaimExpectation{Kind: ActionUpdateTrader, TargetID: "tr-9", BodyHash: "hash-A"}); !errors.Is(err, ErrActionMismatch) {
		t.Fatalf("kind mismatch: %v", err)
	}
	if err := svc.ClaimForExecution(ctx, "other-user", view.ID, ClaimExpectation{Kind: ActionClosePosition, TargetID: "tr-9", BodyHash: "hash-A"}); !errors.Is(err, ErrActionNotFound) {
		t.Fatalf("cross-user token: %v", err)
	}
	if err := svc.ClaimForExecution(ctx, "user-1", view.ID, ClaimExpectation{Kind: ActionClosePosition, TargetID: "tr-9", BodyHash: "hash-A"}); err != nil {
		t.Fatalf("valid claim: %v", err)
	}
	// 已占用的令牌不能二次执行。
	if err := svc.ClaimForExecution(ctx, "user-1", view.ID, ClaimExpectation{Kind: ActionClosePosition, TargetID: "tr-9", BodyHash: "hash-A"}); !errors.Is(err, ErrActionNotPending) {
		t.Fatalf("double claim: %v", err)
	}
}

func TestClaimForExecutionRejectsExpiredPreview(t *testing.T) {
	svc, st := newTestService(t)
	ctx := context.Background()
	view, err := svc.CreatePreview(ctx, "user-1", PreviewInput{
		Kind: ActionDeleteTrader, TargetKind: "trader", TargetID: "tr-2",
		Summary: "delete", RiskNotice: "risk", BodyHash: "",
	})
	if err != nil {
		t.Fatalf("CreatePreview: %v", err)
	}
	// 直接把过期时间拨到过去，模拟 TTL 到期。
	if err := st.GormDB().Model(&pendingAction{}).Where("id = ?", view.ID).
		Update("expires_at", svc.now().Add(-time.Minute)).Error; err != nil {
		t.Fatalf("expire preview: %v", err)
	}
	if err := svc.ClaimForExecution(ctx, "user-1", view.ID, ClaimExpectation{Kind: ActionDeleteTrader, TargetID: "tr-2"}); !errors.Is(err, ErrActionExpired) {
		t.Fatalf("expired claim: %v", err)
	}
}

func TestFinishExecutionRecordsOutcome(t *testing.T) {
	svc, st := newTestService(t)
	ctx := context.Background()
	view, err := svc.CreatePreview(ctx, "user-1", PreviewInput{
		Kind: ActionUpdateTrader, TargetKind: "trader", TargetID: "tr-3",
		Summary: "update", RiskNotice: "risk", BodyHash: "h",
	})
	if err != nil {
		t.Fatalf("CreatePreview: %v", err)
	}
	if err := svc.ClaimForExecution(ctx, "user-1", view.ID, ClaimExpectation{Kind: ActionUpdateTrader, TargetID: "tr-3", BodyHash: "h"}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	svc.FinishExecution(ctx, "user-1", view.ID, errors.New("handler rejected"))
	var row pendingAction
	if err := st.GormDB().Where("id = ?", view.ID).First(&row).Error; err != nil {
		t.Fatalf("load row: %v", err)
	}
	if row.Status != statusFailed || row.Error != "handler rejected" || row.CompletedAt.IsZero() {
		t.Fatalf("failed outcome not recorded: %+v", row)
	}

	success, err := svc.CreatePreview(ctx, "user-1", PreviewInput{
		Kind: ActionUpdateTrader, TargetKind: "trader", TargetID: "tr-3",
		Summary: "update 2", RiskNotice: "risk", BodyHash: "h2",
	})
	if err != nil {
		t.Fatalf("CreatePreview second: %v", err)
	}
	if err := svc.ClaimForExecution(ctx, "user-1", success.ID, ClaimExpectation{Kind: ActionUpdateTrader, TargetID: "tr-3", BodyHash: "h2"}); err != nil {
		t.Fatalf("claim 2: %v", err)
	}
	svc.FinishExecution(ctx, "user-1", success.ID, nil)
	var successRow pendingAction
	if err := st.GormDB().Where("id = ?", success.ID).First(&successRow).Error; err != nil {
		t.Fatalf("load row 2: %v", err)
	}
	if successRow.Status != statusCompleted || successRow.Error != "" {
		t.Fatalf("completed outcome not recorded: %+v", successRow)
	}
}
