package trader

import (
	"fmt"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"time"
)

// CreatePositionSnapshot 从交易所获取当前真实仓位并创建快照仓位
// 此函数将：
// 1. 从数据库删除所有旧的 OPEN 仓位
// 2. 从交易所获取当前真实仓位
// 3. 为每个真实仓位创建 "snapshot" 记录
func CreatePositionSnapshot(traderID, exchangeID, exchangeType string, trader Trader, st *store.Store) error {
	logger.Infof("📸 Creating position snapshot for trader %s (%s)...", traderID, exchangeType)

	positionStore := st.Position()

	// 步骤 1：删除所有 OPEN 仓位
	logger.Infof("🗑️  Deleting all OPEN positions from database...")
	if err := positionStore.DeleteAllOpenPositions(traderID); err != nil {
		return fmt.Errorf("failed to delete open positions: %w", err)
	}
	logger.Infof("✅ Deleted all OPEN positions")

	// 步骤 2：从交易所获取当前仓位
	logger.Infof("📡 Fetching current positions from exchange...")
	positions, err := trader.GetPositions()
	if err != nil {
		return fmt.Errorf("failed to get positions from exchange: %w", err)
	}

	if len(positions) == 0 {
		logger.Infof("✅ No open positions on exchange, snapshot complete")
		return nil
	}

	logger.Infof("📥 Found %d positions on exchange", len(positions))

	// 步骤 3：为每个仓位创建快照记录
	nowMs := time.Now().UnixMilli()
	createdCount := 0

	for _, posMap := range positions {
		// 解析仓位数据
		rawSymbol, _ := posMap["symbol"].(string)
		symbol := market.Normalize(rawSymbol)
		sideStr, _ := posMap["side"].(string)
		positionAmt, _ := posMap["positionAmt"].(float64)
		entryPrice, _ := posMap["entryPrice"].(float64)
		markPrice, _ := posMap["markPrice"].(float64)
		leverage, _ := posMap["leverage"].(float64)

		// 跳过数量为 0 的仓位
		if positionAmt == 0 {
			continue
		}

		// 确定仓位方向
		side := "LONG"
		if sideStr == "short" {
			side = "SHORT"
		}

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
			Leverage:           int(leverage),
			Status:             "OPEN",
			Source:             "snapshot", // 将 source 标记为 snapshot
			CreatedAt:          nowMs,
			UpdatedAt:          nowMs,
		}

		if err := positionStore.CreateOpenPosition(snapshotPosition); err != nil {
			logger.Infof("  ⚠️ Failed to create snapshot position for %s %s: %v", symbol, side, err)
			continue
		}

		logger.Infof("  ✅ Created snapshot: %s %s %.6f @ %.2f (leverage: %dx)",
			symbol, side, positionAmt, entryPrice, int(leverage))
		createdCount++
	}

	logger.Infof("✅ Position snapshot complete: %d positions created", createdCount)
	return nil
}
