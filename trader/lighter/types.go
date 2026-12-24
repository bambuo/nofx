package lighter

import (
	"fmt"
	"strings"

	"golang.org/x/crypto/sha3"
)

// SymbolPrecision symbol 精度信息
type SymbolPrecision struct {
	PricePrecision    int
	QuantityPrecision int
	TickSize          float64 // 价格最小变动单位
	StepSize          float64 // 数量最小步长
}

// AccountBalance 账户余额信息（Lighter）
type AccountBalance struct {
	TotalEquity       float64 `json:"total_equity"`       // 总净值
	AvailableBalance  float64 `json:"available_balance"`  // 可用余额
	MarginUsed        float64 `json:"margin_used"`        // 已用保证金
	UnrealizedPnL     float64 `json:"unrealized_pnl"`     // 未实现 PnL
	MaintenanceMargin float64 `json:"maintenance_margin"` // 维持保证金
}

// Position 仓位信息（Lighter）
type Position struct {
	Symbol           string  `json:"symbol"`            // 交易对
	Side             string  `json:"side"`              // "long" 或 "short"
	Size             float64 `json:"size"`              // 仓位数量
	EntryPrice       float64 `json:"entry_price"`       // 平均入场价
	MarkPrice        float64 `json:"mark_price"`        // 标记价格
	LiquidationPrice float64 `json:"liquidation_price"` // 强平价格
	UnrealizedPnL    float64 `json:"unrealized_pnl"`    // 未实现 PnL
	Leverage         float64 `json:"leverage"`          // 杠杆倍数
	MarginUsed       float64 `json:"margin_used"`       // 已用保证金
}

// CreateOrderRequest 创建订单请求（Lighter）
type CreateOrderRequest struct {
	Symbol      string  `json:"symbol"`        // 交易对
	Side        string  `json:"side"`          // "buy" 或 "sell"
	OrderType   string  `json:"order_type"`    // "market" 或 "limit"
	Quantity    float64 `json:"quantity"`      // Quantity
	Price       float64 `json:"price"`         // 价格（限价单必需）
	ReduceOnly  bool    `json:"reduce_only"`   // 只减仓标志
	TimeInForce string  `json:"time_in_force"` // TimeInForce 取值："GTC"、"IOC"、"FOK"
	PostOnly    bool    `json:"post_only"`     // 仅挂单（仅 maker）
}

// OrderResponse 订单响应（Lighter API）
// 字段名必须与 Lighter API 响应完全一致
type OrderResponse struct {
	FilledQuoteAmount   string `json:"filled_quote_amount"`
	ClientOrderIndex    int64  `json:"client_order_index"`
	OwnerAccountIndex   int64  `json:"owner_account_index"`
	OrderID             string `json:"order_id"`
	OrderIndex          int64  `json:"order_index"`
	MarketIndex         int    `json:"market_index"`
	Side                string `json:"side"`                  // "bid" 或 "ask"
	Type                string `json:"type"`                  // "limit"、"market" 等
	IsAsk               bool   `json:"is_ask"`                // true = 卖出，false = 买入
	Price               string `json:"price"`                 // 字符串形式的价格
	InitialBaseAmount   string `json:"initial_base_amount"`   // 原始数量
	RemainingBaseAmount string `json:"remaining_base_amount"` // 剩余数量
	FilledBaseAmount    string `json:"filled_base_amount"`    // 已成交数量
	Status              string `json:"status"`                // 状态取值："open"、"filled"、"cancelled"
	TriggerPrice        string `json:"trigger_price"`         // 用于止损单
	ReduceOnly          bool   `json:"reduce_only"`
	Timestamp           int64  `json:"timestamp"`
	CreatedAt           int64  `json:"created_at"`
}

// LighterTradeResponse 表示 Lighter trades API 的响应
type LighterTradeResponse struct {
	Code       int            `json:"code"`
	NextCursor string         `json:"next_cursor,omitempty"`
	Trades     []LighterTrade `json:"trades"`
}

// LighterTrade 表示 Lighter API 返回的单笔成交
// API 文档：https://apidocs.lighter.xyz/reference/trades
type LighterTrade struct {
	TradeID      int64  `json:"trade_id"`
	TxHash       string `json:"tx_hash"`
	Type         string `json:"type"`      // "trade"、"liquidation" 等
	MarketID     int    `json:"market_id"` // 需要转换为 symbol
	Size         string `json:"size"`
	Price        string `json:"price"`
	UsdAmount    string `json:"usd_amount"`
	AskID        int64  `json:"ask_id"`
	BidID        int64  `json:"bid_id"`
	AskAccountID int64  `json:"ask_account_id"`
	BidAccountID int64  `json:"bid_account_id"`
	IsMakerAsk   bool   `json:"is_maker_ask"`
	BlockHeight  int64  `json:"block_height"`
	Timestamp    int64  `json:"timestamp"`
	TakerFee     int64  `json:"taker_fee,omitempty"`
	MakerFee     int64  `json:"maker_fee,omitempty"`

	// 仓位变化信息 —— 判断开仓/平仓的关键
	TakerPositionSizeBefore  string `json:"taker_position_size_before"`
	TakerPositionSignChanged bool   `json:"taker_position_sign_changed"`
	MakerPositionSizeBefore  string `json:"maker_position_size_before"`
	MakerPositionSignChanged bool   `json:"maker_position_sign_changed,omitempty"`
}

// parseFloat 将字符串解析为 float64，空字符串返回 0
func parseFloat(s string) (float64, error) {
	if s == "" {
		return 0, nil
	}
	var f float64
	_, err := fmt.Sscanf(s, "%f", &f)
	return f, err
}

// ToChecksumAddress 将 Ethereum 地址转换为 EIP-55 校验和格式
// Lighter API 要求此格式，因为其对地址大小写敏感
func ToChecksumAddress(address string) string {
	// 移除 0x 前缀并转换为小写
	addr := strings.ToLower(strings.TrimPrefix(address, "0x"))
	if len(addr) != 40 {
		return address // 长度无效时返回原值
	}

	// 计算小写地址的 Keccak-256 哈希
	hasher := sha3.NewLegacyKeccak256()
	hasher.Write([]byte(addr))
	hash := hasher.Sum(nil)

	// 构建校验和地址
	var result strings.Builder
	result.WriteString("0x")

	for i, c := range addr {
		// 从哈希中获取对应半字节
		// 哈希中的每个字节包含 2 个半字节（各 4 位）
		hashByte := hash[i/2]
		var nibble byte
		if i%2 == 0 {
			nibble = hashByte >> 4 // 高半字节
		} else {
			nibble = hashByte & 0x0F // 低半字节
		}

		// 如果 nibble >= 8，将字符转为大写（如果是字母）
		if nibble >= 8 && c >= 'a' && c <= 'f' {
			result.WriteByte(byte(c) - 32) // 转换为大写
		} else {
			result.WriteByte(byte(c))
		}
	}

	return result.String()
}
