package trader

import (
	"context"
	"fmt"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"strings"
	"time"
)

// CreatePositionSnapshot 从交易所获取当前真实仓位并创建快照仓位
// 此函数将：
// 1. 从数据库删除所有旧的 OPEN 仓位
// 2. 从交易所获取当前真实仓位
// 3. 为每个真实仓位创建 "snapshot" 记录
func CreatePositionSnapshot(ctx context.Context, traderID, exchangeID, exchangeType string, venue tradingdomain.DerivativePositionReader, st *store.Store) error {
	logger.Infof("📸 正在为交易员 %s（%s）创建仓位快照...", traderID, exchangeType)

	positionStore := st.Position()

	// 步骤 1：删除所有 OPEN 仓位
	logger.Infof("🗑️  正在从数据库删除所有 OPEN 仓位...")
	if err := positionStore.DeleteAllOpenPositions(traderID); err != nil {
		return fmt.Errorf("failed to delete open positions: %w", err)
	}
	logger.Infof("✅ 已删除所有 OPEN 仓位")

	// 步骤 2：从交易所获取当前仓位
	logger.Infof("📡 正在从交易所获取当前仓位...")
	positions, err := venue.Positions(ctx)
	if err != nil {
		return fmt.Errorf("failed to get positions from exchange: %w", err)
	}

	if len(positions) == 0 {
		logger.Infof("✅ 交易所没有未平仓仓位，快照完成")
		return nil
	}

	logger.Infof("📥 在交易所找到 %d 个仓位", len(positions))

	// 步骤 3：为每个仓位创建快照记录
	nowMs := time.Now().UnixMilli()
	createdCount := 0

	for _, position := range positions {
		symbol := market.Normalize(position.Instrument.Symbol)
		positionAmt := position.Quantity.Decimal().InexactFloat64()
		entryPrice := position.EntryPrice.Decimal().InexactFloat64()
		markPrice := position.MarkPrice.Decimal().InexactFloat64()
		leverage := position.Leverage

		// 跳过数量为 0 的仓位
		if positionAmt == 0 {
			continue
		}

		// 确定仓位方向
		side := strings.ToUpper(position.Side.String())

		// 使用当前标记价格作为入场价（近似）
		// 如果 entryPrice 为 0，使用 markPrice
		if entryPrice == 0 {
			entryPrice = markPrice
		}

		snapshotPosition := &store.TraderPosition{
			TraderID:           traderID,
			ExchangeID:         exchangeID,
			ExchangeType:       exchangeType,
			ExchangePositionID: fmt.Sprintf("snapshot_%s_%s_%d", symbol, side, nowMs),
			Symbol:             symbol,
			Side:               side,
			Quantity:           positionAmt,
			EntryPrice:         entryPrice,
			EntryOrderID:       "snapshot", // 标记为快照
			EntryTime:          nowMs,
			Leverage:           leverage,
			Status:             "OPEN",
			Source:             "snapshot", // 将 source 标记为 snapshot
			CreatedAt:          nowMs,
			UpdatedAt:          nowMs,
		}

		if err := positionStore.CreateOpenPosition(snapshotPosition); err != nil {
			logger.Infof("  ⚠️ 为 %s %s 创建快照仓位失败：%v", symbol, side, err)
			continue
		}

		logger.Infof("  ✅ 已创建快照：%s %s %.6f @ %.2f（杠杆：%dx）",
			symbol, side, positionAmt, entryPrice, leverage)
		createdCount++
	}

	logger.Infof("✅ 仓位快照完成：已创建 %d 个仓位", createdCount)
	return nil
}
