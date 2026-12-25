package trader

import (
	tradingdomain "nofx/domain/trading"
	"nofx/trader/types"
)

// 为兼容现有导入路径重新导出领域执行类型与旧成交解析 DTO。
type (
	ClosedPnLRecord = types.ClosedPnLRecord
	TradeRecord     = types.TradeRecord
	Trader          = types.Trader
	DerivativeVenue = tradingdomain.DerivativeVenue
	SpotVenue       = tradingdomain.SpotVenue
	OpenOrder       = types.OpenOrder
)
