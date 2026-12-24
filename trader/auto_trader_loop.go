package trader

import (
	"context"
	"encoding/json"
	"fmt"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/provider/hyperliquid"
	"nofx/store"
	"strings"
	"time"
)

// runCycle 运行一个交易周期（使用 AI 完整决策）
func (at *AutoTrader) runCycle() error {
	at.callCount++

	logger.Info("\n" + strings.Repeat("=", 70) + "\n")
	logger.Infof("⏰ %s - AI decision cycle #%d", time.Now().Format("2006-01-02 15:04:05"), at.callCount)
	logger.Info(strings.Repeat("=", 70))

	// 0. 检查交易员是否已停止（提前退出，防止调用 Stop() 后交易）
	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	if !running {
		at.logInfof("⏹ Trader is stopped, aborting cycle #%d", at.callCount)
		return nil
	}

	at.reconcilePendingOpens()

	if err := at.reloadStrategyConfigIfChanged(); err != nil {
		at.logWarnf("⚠️ Strategy refresh failed, using current in-memory config: %v", err)
	}

	// 创建决策记录
	record := &store.DecisionRecord{
		ExecutionLog: []string{},
		Success:      true,
	}

	// 1. 检查是否需要停止交易
	if time.Now().Before(at.stopUntil) {
		remaining := at.stopUntil.Sub(time.Now())
		at.logWarnf("⏸ Risk control: Trading paused, remaining %.0f minutes", remaining.Minutes())
		record.Success = false
		record.ErrorMessage = fmt.Sprintf("Risk control paused, remaining %.0f minutes", remaining.Minutes())
		if err := at.saveDecision(record); err != nil {
			at.logWarnf("⚠ Failed to save decision record: %v", err)
		}
		return nil
	}

	// 2. 重置当日盈亏（每天重置）
	if time.Since(at.lastResetTime) > 24*time.Hour {
		at.dailyPnL = 0
		at.lastResetTime = time.Now()
		logger.Info("📅 Daily P&L reset")
	}

	// 4. 收集交易上下文
	ctx, err := at.buildTradingContext()
	if err != nil {
		at.logErrorf("failed to build trading context: %v", err)
		record.Success = false
		record.ErrorMessage = fmt.Sprintf("Failed to build trading context: %v", err)
		if saveErr := at.saveDecision(record); saveErr != nil {
			at.logWarnf("⚠ Failed to save decision record: %v", saveErr)
		}
		return fmt.Errorf("failed to build trading context: %w", err)
	}

	// 独立保存净值快照（与 AI 决策解耦，用于绘制收益曲线）
	// 注意：必须在检查候选币种前调用，确保净值始终被记录
	at.saveEquitySnapshot(ctx)

	// 如果没有可用候选币种，记录日志但不报错
	if len(ctx.CandidateCoins) == 0 {
		at.logInfof("ℹ️ No candidate coins available, skipping this cycle")
		record.Success = true // 不是错误，只是暂无候选币种
		record.ExecutionLog = append(record.ExecutionLog, "No candidate coins available, cycle skipped")
		record.AccountState = store.AccountSnapshot{
			TotalBalance:          ctx.Account.TotalEquity,
			AvailableBalance:      ctx.Account.AvailableBalance,
			TotalUnrealizedProfit: ctx.Account.UnrealizedPnL,
			PositionCount:         ctx.Account.PositionCount,
			InitialBalance:        at.initialBalance,
		}
		if err := at.saveDecision(record); err != nil {
			at.logWarnf("⚠ Failed to save decision record: %v", err)
		}
		return nil
	}

	logger.Info(strings.Repeat("=", 70))
	for _, coin := range ctx.CandidateCoins {
		record.CandidateCoins = append(record.CandidateCoins, coin.Symbol)
	}

	at.logInfof("📊 Account equity: %.2f USDT | Available: %.2f USDT | Positions: %d",
		ctx.Account.TotalEquity, ctx.Account.AvailableBalance, ctx.Account.PositionCount)

	// 5. 使用策略引擎调用 AI 决策
	at.logInfof("🤖 Requesting AI analysis and decision... [Strategy Engine]")
	aiDecision, err := kernel.GetFullDecisionWithStrategy(ctx, at.mcpClient, at.strategyEngine, "balanced")

	if aiDecision != nil && aiDecision.AIRequestDurationMs > 0 {
		record.AIRequestDurationMs = aiDecision.AIRequestDurationMs
		at.logInfof("⏱️ AI call duration: %.2f seconds", float64(record.AIRequestDurationMs)/1000)
		record.ExecutionLog = append(record.ExecutionLog,
			fmt.Sprintf("AI call duration: %d ms", record.AIRequestDurationMs))
	}

	// 即使出错也保存思维链、决策和输入提示词（用于调试）
	if aiDecision != nil {
		record.SystemPrompt = aiDecision.SystemPrompt // 保存系统提示词
		record.InputPrompt = aiDecision.UserPrompt
		record.CoTTrace = aiDecision.CoTTrace
		record.RawResponse = aiDecision.RawResponse // 保存原始 AI 响应以供调试
		if len(aiDecision.Decisions) > 0 {
			decisionJSON, _ := json.MarshalIndent(aiDecision.Decisions, "", "  ")
			record.DecisionJSON = string(decisionJSON)
		}
	}

	if err != nil {
		at.consecutiveAIFailures++
		record.Success = false
		record.ErrorMessage = fmt.Sprintf("Failed to get AI decision: %v", err)

		// 连续失败 3 次后启用安全模式
		if at.consecutiveAIFailures >= 3 && !at.safeMode {
			at.safeMode = true
			at.safeModeReason = fmt.Sprintf("AI failed %d consecutive times: %v", at.consecutiveAIFailures, err)
			at.logErrorf("🛡️ SAFE MODE ACTIVATED — AI failed %d times in a row. No new positions will be opened. Existing positions are protected with current stop-loss settings.", at.consecutiveAIFailures)
			at.logErrorf("🛡️ Reason: %v", err)
			at.logErrorf("🛡️ Action: Will keep trying AI each cycle. Safe mode auto-deactivates when AI recovers.")
		}

		// 输出系统提示词和 AI 思维链（即使出错也输出以便调试）
		if aiDecision != nil {
			logger.Info("\n" + strings.Repeat("=", 70) + "\n")
			logger.Infof("📋 System prompt (error case)")
			logger.Info(strings.Repeat("=", 70))
			logger.Info(aiDecision.SystemPrompt)
			logger.Info(strings.Repeat("=", 70))

			if aiDecision.CoTTrace != "" {
				logger.Info("\n" + strings.Repeat("-", 70) + "\n")
				logger.Info("💭 AI chain of thought analysis (error case):")
				logger.Info(strings.Repeat("-", 70))
				logger.Info(aiDecision.CoTTrace)
				logger.Info(strings.Repeat("-", 70))
			}
		}

		if saveErr := at.saveDecision(record); saveErr != nil {
			at.logWarnf("⚠ Failed to save decision record: %v", saveErr)
		}

		// 安全模式下不返回错误 —— 保持循环运行，下周期重试
		if at.safeMode {
			at.logWarnf("🛡️ Safe mode: skipping this cycle, will retry in %v", at.config.ScanInterval)
			return nil
		}

		return fmt.Errorf("failed to get AI decision: %w", err)
	}

	// AI 成功 —— 重置失败计数器并停用安全模式
	if at.consecutiveAIFailures > 0 {
		at.logInfof("✅ AI recovered after %d consecutive failures", at.consecutiveAIFailures)
	}
	at.consecutiveAIFailures = 0
	if at.safeMode {
		at.logInfof("🛡️ SAFE MODE DEACTIVATED — AI is working again. Resuming normal trading.")
		at.safeMode = false
		at.safeModeReason = ""
	}

	// // 旧停用代码：5. 输出系统提示词
	// 旧停用代码：logger.Infof("\n" + strings.Repeat("=", 70))
	// 旧停用代码：logger.Infof("📋 System prompt [template: %s]", at.systemPromptTemplate)
	// 旧停用代码：logger.Info(strings.Repeat("=", 70))
	// 旧停用代码：logger.Info(decision.SystemPrompt)
	// 旧停用代码：logger.Infof(strings.Repeat("=", 70) + "\n")

	// 6. 输出 AI 思维链
	// 旧停用代码：logger.Infof("\n" + strings.Repeat("-", 70))
	// 旧停用代码：logger.Info("💭 AI chain of thought analysis:")
	// 旧停用代码：logger.Info(strings.Repeat("-", 70))
	// 旧停用代码：logger.Info(decision.CoTTrace)
	// 旧停用代码：logger.Infof(strings.Repeat("-", 70) + "\n")

	// 7. 输出 AI 决策
	// 旧停用代码：logger.Infof("📋 AI decision list (%d items):\n", len(kernel.Decisions))
	// 旧停用代码：for i, d := range kernel.Decisions {
	//     旧停用代码：logger.Infof("  [%d] %s: %s - %s", i+1, d.Symbol, d.Action, d.Reasoning)
	//     旧停用代码：if d.Action == "open_long" || d.Action == "open_short" {
	//        旧停用代码：logger.Infof("      Leverage: %dx | Position: %.2f USDT | Stop loss: %.4f | Take profit: %.4f",
	//           旧停用代码：d.Leverage, d.PositionSizeUSD, d.StopLoss, d.TakeProfit)
	//     }
	// }
	logger.Info()
	logger.Info(strings.Repeat("-", 70))
	// 8. 排序决策：确保先平仓再开仓（防止仓位叠加溢出）
	logger.Info(strings.Repeat("-", 70))

	if len(aiDecision.Proposals) != len(aiDecision.Decisions) {
		return fmt.Errorf("AI decision contained %d wire decisions but %d validated proposals", len(aiDecision.Decisions), len(aiDecision.Proposals))
	}

	// 8. 排序提议：先平仓，再开仓，最后 hold/wait。
	sortedProposals := tradingdomain.SortProposals(aiDecision.Proposals)
	sortedProposals = at.filterProposalsToStrategyUniverse(sortedProposals, ctx)

	logger.Info("🔄 Execution order (optimized): Close positions first → Open positions later")
	for i, proposal := range sortedProposals {
		logger.Infof("  [%d] %s %s", i+1, proposal.Symbol(), proposal.Action())
	}
	logger.Info()

	// 执行任何决策前检查交易员是否已停止（防止 Stop() 后交易）
	at.isRunningMutex.RLock()
	running = at.isRunning
	at.isRunningMutex.RUnlock()
	if !running {
		at.logInfof("⏹ Trader stopped before decision execution, aborting cycle #%d", at.callCount)
		return nil
	}

	// 安全模式：过滤开仓，仅允许平仓/持有
	if at.safeMode {
		filtered := make([]tradingdomain.Proposal, 0, len(sortedProposals))
		for _, proposal := range sortedProposals {
			if proposal.Action().IsOpen() {
				at.logWarnf("🛡️ Safe mode: BLOCKED %s %s (no new positions allowed)", proposal.Action(), proposal.Symbol())
				continue
			}
			filtered = append(filtered, proposal)
		}
		sortedProposals = filtered
		if len(sortedProposals) == 0 {
			at.logInfof("🛡️ Safe mode: all decisions were open positions, nothing to execute")
		}
	}

	// 执行决策并记录结果。交易节流在此处应用，
	// 紧邻下单之前，因此 AI 频繁变更不会直接变成实盘订单。
	opensAllowedThisCycle := 0
	for _, proposal := range sortedProposals {
		// 每个决策前检查交易员是否已停止（允许执行过程中立即停止）
		at.isRunningMutex.RLock()
		running = at.isRunning
		at.isRunningMutex.RUnlock()
		if !running {
			at.logInfof("⏹ Trader stopped during decision execution, aborting remaining decisions")
			break
		}

		actionRecord := decisionActionRecord(proposal)

		if reason := at.proposalThrottleReason(proposal, ctx, opensAllowedThisCycle); reason != "" {
			at.logWarnf("🧊 %s %s blocked: %s", proposal.Symbol(), proposal.Action(), reason)
			actionRecord.Error = reason
			record.ExecutionLog = append(record.ExecutionLog, fmt.Sprintf("🧊 %s %s blocked: %s", proposal.Symbol(), proposal.Action(), reason))
			record.Decisions = append(record.Decisions, actionRecord)
			continue
		}
		if proposal.Action().IsOpen() {
			opensAllowedThisCycle++
		}

		if err := at.executeProposalWithRecord(proposal, &actionRecord); err != nil {
			at.logErrorf("❌ Failed to execute decision (%s %s): %v", proposal.Symbol(), proposal.Action(), err)
			actionRecord.Error = err.Error()
			record.ExecutionLog = append(record.ExecutionLog, fmt.Sprintf("❌ %s %s failed: %v", proposal.Symbol(), proposal.Action(), err))
		} else {
			actionRecord.Success = true
			record.ExecutionLog = append(record.ExecutionLog, fmt.Sprintf("✓ %s %s succeeded", proposal.Symbol(), proposal.Action()))
			// 成功执行后短暂延迟
			time.Sleep(1 * time.Second)
		}

		record.Decisions = append(record.Decisions, actionRecord)
	}

	// 9. 保存决策记录
	if err := at.saveDecision(record); err != nil {
		at.logWarnf("⚠ Failed to save decision record: %v", err)
	}

	return nil
}

func normalizeUniverseSymbol(symbol string) string {
	return market.Normalize(strings.TrimSpace(symbol))
}

// universeBaseKey 返回用于模糊候选匹配的裸基础代码。
// AI 有时会把候选项返回为 "QNTUSDC"、"QNT-USDC"、
// "QNTUSDT"，甚至仅返回 "QNT"，而不是我们在提示词中提供的
// 规范形式 "xyz:QNT"。它们都对应同一个 Hyperliquid
// 标的，因此只要基础代码匹配允许候选的基础代码，
// 我们接受任一种写法。
func universeBaseKey(symbol string) string {
	s := strings.ToUpper(strings.TrimSpace(symbol))
	if s == "" {
		return ""
	}
	// 去掉任意 xyz:/XYZ: 前缀。
	s = strings.TrimPrefix(s, "XYZ:")
	// 按明确程度依次去掉常见计价后缀。
	for _, suf := range []string{"-USDC", "-USDT", "USDC", "USDT", "USD"} {
		if strings.HasSuffix(s, suf) && len(s) > len(suf) {
			s = strings.TrimSuffix(s, suf)
			break
		}
	}
	// 规范化别名（TESLA -> TSLA、ROBINHOOD -> HOOD 等）。
	return hyperliquid.NormalizeXYZAlias(s)
}

func decisionActionRecord(proposal tradingdomain.Proposal) store.DecisionAction {
	record := store.DecisionAction{
		Action: proposal.Action().String(), Symbol: proposal.Symbol(),
		Confidence: proposal.Confidence(), Reasoning: proposal.Reasoning(),
		Timestamp: time.Now().UTC(), Success: false,
	}
	if open, ok := proposal.(tradingdomain.OpenPosition); ok {
		record.Leverage = open.Leverage()
		record.StopLoss = open.StopLoss()
		record.TakeProfit = open.TakeProfit()
	}
	return record
}

func (at *AutoTrader) filterProposalsToStrategyUniverse(proposals []tradingdomain.Proposal, ctx *kernel.Context) []tradingdomain.Proposal {
	if ctx == nil || len(proposals) == 0 {
		return proposals
	}

	allowed := make(map[string]bool, len(ctx.CandidateCoins))
	allowedBases := make(map[string]bool, len(ctx.CandidateCoins))
	canonicalBySymbol := make(map[string]string, len(ctx.CandidateCoins)+len(ctx.Positions))
	for _, coin := range ctx.CandidateCoins {
		normalized := normalizeUniverseSymbol(coin.Symbol)
		allowed[normalized] = true
		canonicalBySymbol[normalized] = coin.Symbol
		if base := universeBaseKey(coin.Symbol); base != "" {
			allowedBases[base] = true
		}
	}

	positions := make(map[string]bool, len(ctx.Positions))
	positionBases := make(map[string]bool, len(ctx.Positions))
	for _, pos := range ctx.Positions {
		normalized := normalizeUniverseSymbol(pos.Symbol)
		positions[normalized] = true
		if _, exists := canonicalBySymbol[normalized]; !exists {
			canonicalBySymbol[normalized] = pos.Symbol
		}
		if base := universeBaseKey(pos.Symbol); base != "" {
			positionBases[base] = true
		}
	}

	filtered := make([]tradingdomain.Proposal, 0, len(proposals))
	for _, proposal := range proposals {
		sym := normalizeUniverseSymbol(proposal.Symbol())
		if sym == "" || sym == "ALL" {
			filtered = append(filtered, proposal)
			continue
		}

		if allowed[sym] || positions[sym] {
			if canonical := canonicalBySymbol[sym]; canonical != "" && canonical != proposal.Symbol() {
				proposal = tradingdomain.RewriteSymbol(proposal, canonical)
			}
			filtered = append(filtered, proposal)
			continue
		}

		// 回退到基础代码匹配，使 "QNTUSDC" 等 AI 输出仍能
		// 解析为候选 "xyz:QNT"。将决策的 symbol 重写为
		// 规范形式，以便下游下单正常工作。
		if base := universeBaseKey(proposal.Symbol()); base != "" {
			if allowedBases[base] || positionBases[base] {
				if canonical := canonicalUniverseSymbolForBase(ctx, base); canonical != "" {
					proposal = tradingdomain.RewriteSymbol(proposal, canonical)
				}
				filtered = append(filtered, proposal)
				continue
			}
		}

		if proposal.Action().IsOpen() {
			at.logWarnf("🚫 Blocked AI %s for %s: symbol is outside strategy candidate universe", proposal.Action(), proposal.Symbol())
		} else {
			at.logWarnf("🚫 Dropped AI decision for %s: symbol is outside strategy candidate universe", proposal.Symbol())
		}
	}
	return filtered
}

// canonicalUniverseSymbolForBase 查找具有指定基础代码的规范候选或仓位
// symbol，用于将 AI 决策的 symbol（例如 "QNTUSDC"）重写为
// 订单管道期望的形式（"xyz:QNT"）。
func canonicalUniverseSymbolForBase(ctx *kernel.Context, base string) string {
	for _, coin := range ctx.CandidateCoins {
		if universeBaseKey(coin.Symbol) == base {
			return coin.Symbol
		}
	}
	for _, pos := range ctx.Positions {
		if universeBaseKey(pos.Symbol) == base {
			return pos.Symbol
		}
	}
	return ""
}

// buildTradingContext 构建交易上下文
func (at *AutoTrader) buildTradingContext() (*kernel.Context, error) {
	// 1. 从执行端口获取规范账户和仓位快照。
	account, err := at.executionVenue().AccountSnapshot(context.Background())
	if err != nil {
		return nil, fmt.Errorf("failed to get account balance: %w", err)
	}
	totalEquity := account.TotalEquity.InexactFloat64()
	totalUnrealizedProfit := account.UnrealizedPnL.InexactFloat64()
	availableBalance := account.AvailableBalance.InexactFloat64()

	positions, err := at.executionVenue().Positions(context.Background())
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}

	positionInfos := make([]kernel.PositionInfo, 0, len(positions))
	totalMarginUsed := 0.0
	currentPositionKeys := make(map[string]bool)
	for _, pos := range positions {
		if pos.Quantity.IsZero() {
			continue
		}
		symbol := pos.Instrument.Symbol
		side := pos.Side.String()
		quantity := pos.Quantity.Decimal().InexactFloat64()
		entryPrice := pos.EntryPrice.Decimal().InexactFloat64()
		markPrice := pos.MarkPrice.Decimal().InexactFloat64()
		unrealizedPnl := pos.UnrealizedPnL.Amount().InexactFloat64()
		liquidationPrice := pos.LiquidationPrice.Decimal().InexactFloat64()
		leverage := pos.Leverage
		if leverage <= 0 {
			leverage = 10
		}
		marginUsed := pos.MarginUsed.Amount().InexactFloat64()
		if marginUsed <= 0 && markPrice > 0 {
			marginUsed = quantity * markPrice / float64(leverage)
		}
		totalMarginUsed += marginUsed
		pnlPct := calculatePnLPercentage(unrealizedPnl, marginUsed)

		posKey := symbol + "_" + side
		currentPositionKeys[posKey] = true
		var updateTime int64
		if at.store != nil {
			if dbPos, err := at.store.Position().GetOpenPositionBySymbol(at.id, symbol, side); err == nil && dbPos != nil && dbPos.EntryTime > 0 {
				updateTime = dbPos.EntryTime
			}
		}
		if updateTime == 0 && !pos.OpenedAt.IsZero() {
			updateTime = pos.OpenedAt.UnixMilli()
		}
		if updateTime == 0 {
			if _, exists := at.positionFirstSeenTime[posKey]; !exists {
				at.positionFirstSeenTime[posKey] = time.Now().UnixMilli()
			}
			updateTime = at.positionFirstSeenTime[posKey]
		}
		at.peakPnLCacheMutex.RLock()
		peakPnlPct := at.peakPnLCache[posKey]
		at.peakPnLCacheMutex.RUnlock()
		positionInfos = append(positionInfos, kernel.PositionInfo{
			Symbol: symbol, Side: side, EntryPrice: entryPrice, MarkPrice: markPrice,
			Quantity: quantity, Leverage: leverage, UnrealizedPnL: unrealizedPnl,
			UnrealizedPnLPct: pnlPct, PeakPnLPct: peakPnlPct,
			LiquidationPrice: liquidationPrice, MarginUsed: marginUsed, UpdateTime: updateTime,
		})
	}
	for key := range at.positionFirstSeenTime {
		if !currentPositionKeys[key] {
			delete(at.positionFirstSeenTime, key)
		}
	}

	// 3. 使用策略引擎获取候选币种（必须有策略引擎）
	var candidateCoins []kernel.CandidateCoin
	if at.strategyEngine == nil {
		at.logWarnf("⚠️ No strategy engine configured, skipping candidate coins")
	} else {
		coins, err := at.strategyEngine.GetCandidateCoins()
		if err != nil {
			// 记录警告但不失败 —— 净值快照仍应保存
			at.logWarnf("⚠️ Failed to get candidate coins: %v (will use empty list)", err)
		} else {
			candidateCoins = coins
			logger.Infof("📋 [%s] Strategy engine fetched candidate coins: %d", at.name, len(candidateCoins))
		}
	}

	// 4. 计算总盈亏
	totalPnL := totalEquity - at.initialBalance
	totalPnLPct := 0.0
	if at.initialBalance > 0 {
		totalPnLPct = (totalPnL / at.initialBalance) * 100
	}

	marginUsedPct := 0.0
	if totalEquity > 0 {
		marginUsedPct = (totalMarginUsed / totalEquity) * 100
	}

	// 5. 从策略配置获取杠杆
	strategyConfig := at.strategyEngine.GetConfig()
	btcEthLeverage := strategyConfig.RiskControl.BTCETHMaxLeverage
	altcoinLeverage := strategyConfig.RiskControl.AltcoinMaxLeverage
	logger.Infof("📋 [%s] Strategy leverage config: BTC/ETH=%dx, Altcoin=%dx", at.name, btcEthLeverage, altcoinLeverage)

	// 6. 构建上下文
	ctx := &kernel.Context{
		CurrentTime:     time.Now().UTC().Format("2006-01-02 15:04:05 UTC"),
		RuntimeMinutes:  int(time.Since(at.startTime).Minutes()),
		CallCount:       at.callCount,
		BTCETHLeverage:  btcEthLeverage,
		AltcoinLeverage: altcoinLeverage,
		Account: kernel.AccountInfo{
			TotalEquity:      totalEquity,
			AvailableBalance: availableBalance,
			UnrealizedPnL:    totalUnrealizedProfit,
			TotalPnL:         totalPnL,
			TotalPnLPct:      totalPnLPct,
			MarginUsed:       totalMarginUsed,
			MarginUsedPct:    marginUsedPct,
			PositionCount:    len(positionInfos),
		},
		Positions:      positionInfos,
		CandidateCoins: candidateCoins,
	}

	// 7. 添加近期已平仓交易（如果 store 可用）
	if at.store != nil {
		// 获取最近 10 笔已平仓交易作为 AI 上下文
		recentTrades, err := at.store.Position().GetRecentTrades(at.id, 10)
		if err != nil {
			at.logWarnf("⚠️ Failed to get recent trades: %v", err)
		} else {
			logger.Infof("📊 [%s] Found %d recent closed trades for AI context", at.name, len(recentTrades))
			for _, trade := range recentTrades {
				// 将 Unix 时间戳转换为格式化字符串，提升 AI 可读性
				entryTimeStr := ""
				if trade.EntryTime > 0 {
					entryTimeStr = time.Unix(trade.EntryTime, 0).UTC().Format("01-02 15:04 UTC")
				}
				exitTimeStr := ""
				if trade.ExitTime > 0 {
					exitTimeStr = time.Unix(trade.ExitTime, 0).UTC().Format("01-02 15:04 UTC")
				}

				ctx.RecentOrders = append(ctx.RecentOrders, kernel.RecentOrder{
					Symbol:       trade.Symbol,
					Side:         trade.Side,
					EntryPrice:   trade.EntryPrice,
					ExitPrice:    trade.ExitPrice,
					RealizedPnL:  trade.RealizedPnL,
					PnLPct:       trade.PnLPct,
					EntryTime:    entryTimeStr,
					ExitTime:     exitTimeStr,
					HoldDuration: trade.HoldDuration,
				})
			}
		}
		// 获取交易统计作为 AI 上下文
		stats, err := at.store.Position().GetFullStats(at.id)
		if err != nil {
			at.logWarnf("⚠️ Failed to get trading stats: %v", err)
		} else if stats == nil {
			at.logWarnf("⚠️ GetFullStats returned nil")
		} else if stats.TotalTrades == 0 {
			at.logWarnf("⚠️ GetFullStats returned 0 trades")
		} else {
			ctx.TradingStats = &kernel.TradingStats{
				TotalTrades:    stats.TotalTrades,
				WinRate:        stats.WinRate,
				ProfitFactor:   stats.ProfitFactor,
				SharpeRatio:    stats.SharpeRatio,
				TotalPnL:       stats.TotalPnL,
				AvgWin:         stats.AvgWin,
				AvgLoss:        stats.AvgLoss,
				MaxDrawdownPct: stats.MaxDrawdownPct,
			}
			logger.Infof("📈 [%s] Trading stats: %d trades, %.1f%% win rate, PF=%.2f, Sharpe=%.2f, DD=%.1f%%",
				at.name, stats.TotalTrades, stats.WinRate, stats.ProfitFactor, stats.SharpeRatio, stats.MaxDrawdownPct)
		}
	} else {
		at.logWarnf("⚠️ Store is nil, cannot get recent trades")
	}

	return ctx, nil
}
