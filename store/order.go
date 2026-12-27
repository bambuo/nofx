package store

import (
	"fmt"
	"strconv"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// TraderOrder 订单记录
// 所有时间字段使用 UTC 的 int64 毫秒时间戳，避免时区问题
type TraderOrder struct {
	ID                int64   `gorm:"primaryKey;autoIncrement" json:"id"`
	TraderID          string  `gorm:"column:trader_id;not null;index:idx_orders_trader_id" json:"trader_id"`
	ExchangeID        string  `gorm:"column:exchange_id;not null;default:''" json:"exchange_id"`
	ExchangeType      string  `gorm:"column:exchange_type;not null;default:''" json:"exchange_type"`
	ExchangeOrderID   string  `gorm:"column:exchange_order_id;not null;uniqueIndex:idx_orders_exchange_unique,priority:2" json:"exchange_order_id"`
	ClientOrderID     string  `gorm:"column:client_order_id;default:''" json:"client_order_id"`
	Symbol            string  `gorm:"column:symbol;not null;index:idx_orders_symbol" json:"symbol"`
	Side              string  `gorm:"column:side;not null" json:"side"`
	PositionSide      string  `gorm:"column:position_side;default:''" json:"position_side"`
	Type              string  `gorm:"column:type;not null" json:"type"`
	TimeInForce       string  `gorm:"column:time_in_force;default:GTC" json:"time_in_force"`
	Quantity          float64 `gorm:"column:quantity;not null" json:"quantity"`
	Price             float64 `gorm:"column:price;default:0" json:"price"`
	StopPrice         float64 `gorm:"column:stop_price;default:0" json:"stop_price"`
	Status            string  `gorm:"column:status;not null;default:NEW;index:idx_orders_status" json:"status"`
	FilledQuantity    float64 `gorm:"column:filled_quantity;default:0" json:"filled_quantity"`
	AvgFillPrice      float64 `gorm:"column:avg_fill_price;default:0" json:"avg_fill_price"`
	Commission        float64 `gorm:"column:commission;default:0" json:"commission"`
	CommissionAsset   string  `gorm:"column:commission_asset;default:USDT" json:"commission_asset"`
	Leverage          int     `gorm:"column:leverage;default:1" json:"leverage"`
	ReduceOnly        bool    `gorm:"column:reduce_only;default:false" json:"reduce_only"`
	ClosePosition     bool    `gorm:"column:close_position;default:false" json:"close_position"`
	WorkingType       string  `gorm:"column:working_type;default:CONTRACT_PRICE" json:"working_type"`
	PriceProtect      bool    `gorm:"column:price_protect;default:false" json:"price_protect"`
	OrderAction       string  `gorm:"column:order_action;default:''" json:"order_action"`
	RelatedPositionID int64   `gorm:"column:related_position_id;default:0" json:"related_position_id"`
	CreatedAt         int64   `gorm:"column:created_at" json:"created_at"` // UTC Unix 毫秒时间戳
	UpdatedAt         int64   `gorm:"column:updated_at" json:"updated_at"` // UTC Unix 毫秒时间戳
	FilledAt          int64   `gorm:"column:filled_at" json:"filled_at"`   // UTC Unix 毫秒时间戳
}

// TableName 返回 TraderOrder 的表名
func (TraderOrder) TableName() string {
	return "trader_orders"
}

// TraderFill 成交记录
// 所有时间字段使用 UTC 的 int64 毫秒时间戳，避免时区问题
type TraderFill struct {
	ID              int64   `gorm:"primaryKey;autoIncrement" json:"id"`
	TraderID        string  `gorm:"column:trader_id;not null;index:idx_fills_trader_id" json:"trader_id"`
	ExchangeID      string  `gorm:"column:exchange_id;not null;default:''" json:"exchange_id"`
	ExchangeType    string  `gorm:"column:exchange_type;not null;default:''" json:"exchange_type"`
	OrderID         int64   `gorm:"column:order_id;not null;index:idx_fills_order_id" json:"order_id"`
	ExchangeOrderID string  `gorm:"column:exchange_order_id;not null" json:"exchange_order_id"`
	ExchangeTradeID string  `gorm:"column:exchange_trade_id;not null;uniqueIndex:idx_fills_exchange_unique,priority:2" json:"exchange_trade_id"`
	Symbol          string  `gorm:"column:symbol;not null" json:"symbol"`
	Side            string  `gorm:"column:side;not null" json:"side"`
	Price           float64 `gorm:"column:price;not null" json:"price"`
	Quantity        float64 `gorm:"column:quantity;not null" json:"quantity"`
	QuoteQuantity   float64 `gorm:"column:quote_quantity;not null" json:"quote_quantity"`
	Commission      float64 `gorm:"column:commission;not null" json:"commission"`
	CommissionAsset string  `gorm:"column:commission_asset;not null" json:"commission_asset"`
	RealizedPnL     float64 `gorm:"column:realized_pnl;default:0" json:"realized_pnl"`
	IsMaker         bool    `gorm:"column:is_maker;default:false" json:"is_maker"`
	CreatedAt       int64   `gorm:"column:created_at" json:"created_at"` // UTC Unix 毫秒时间戳
}

// TableName 返回 TraderFill 的表名
func (TraderFill) TableName() string {
	return "trader_fills"
}

// OrderStore 订单存储
type OrderStore struct {
	db *gorm.DB
}

// NewOrderStore 创建订单存储实例
func NewOrderStore(db *gorm.DB) *OrderStore {
	return &OrderStore{db: db}
}

// InitTables 初始化订单表
func (s *OrderStore) InitTables() error {
	// PostgreSQL 中先检查表是否存在，以避免 AutoMigrate 索引冲突
	if s.db.Dialector.Name() == "postgres" {
		var ordersExist, fillsExist int64
		s.db.Raw(`SELECT COUNT(*) FROM information_schema.tables WHERE table_name = 'trader_orders'`).Scan(&ordersExist)
		s.db.Raw(`SELECT COUNT(*) FROM information_schema.tables WHERE table_name = 'trader_fills'`).Scan(&fillsExist)

		if ordersExist > 0 && fillsExist > 0 {
			// 表已存在 —— 将 INTEGER 列修正为 BOOLEAN（源于早期迁移）
			// 需要：删除默认值 -> 更改类型 -> 设置新默认值
			boolColumns := []struct{ table, col string }{
				{"trader_orders", "reduce_only"},
				{"trader_orders", "close_position"},
				{"trader_orders", "price_protect"},
				{"trader_fills", "is_maker"},
			}
			for _, c := range boolColumns {
				s.db.Exec(fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s DROP DEFAULT", c.table, c.col))
				s.db.Exec(fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s TYPE BOOLEAN USING %s::int::boolean", c.table, c.col, c.col))
				s.db.Exec(fmt.Sprintf("ALTER TABLE %s ALTER COLUMN %s SET DEFAULT false", c.table, c.col))
			}

			// 将时间戳列迁移为 bigint（UTC Unix 毫秒时间戳）
			// 迁移前检查列是否仍为 timestamp 类型
			timestampColumns := []struct{ table, col string }{
				{"trader_orders", "created_at"},
				{"trader_orders", "updated_at"},
				{"trader_orders", "filled_at"},
				{"trader_fills", "created_at"},
			}
			for _, c := range timestampColumns {
				var dataType string
				s.db.Raw(`SELECT data_type FROM information_schema.columns WHERE table_name = ? AND column_name = ?`, c.table, c.col).Scan(&dataType)
				if dataType == "timestamp with time zone" || dataType == "timestamp without time zone" {
					// 将 timestamp 转换为 Unix 毫秒时间戳（bigint）
					s.db.Exec(fmt.Sprintf(`ALTER TABLE %s ALTER COLUMN %s TYPE BIGINT USING EXTRACT(EPOCH FROM %s) * 1000`, c.table, c.col, c.col))
				}
			}

			// 确保索引存在
			s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_orders_exchange_unique ON trader_orders(exchange_id, exchange_order_id)`)
			s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_orders_client_unique ON trader_orders(trader_id, client_order_id) WHERE client_order_id <> ''`)
			s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_fills_exchange_unique ON trader_fills(exchange_id, exchange_trade_id)`)
			s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_orders_trader_id ON trader_orders(trader_id)`)
			s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_orders_symbol ON trader_orders(symbol)`)
			s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_orders_status ON trader_orders(status)`)
			s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_fills_trader_id ON trader_fills(trader_id)`)
			s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_fills_order_id ON trader_fills(order_id)`)
			return nil
		}
	}

	if err := s.db.AutoMigrate(&TraderOrder{}, &TraderFill{}); err != nil {
		return fmt.Errorf("failed to migrate order tables: %w", err)
	}

	// 为 exchange_id + exchange_order_id 创建唯一复合索引
	s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_orders_exchange_unique ON trader_orders(exchange_id, exchange_order_id)`)
	s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_orders_client_unique ON trader_orders(trader_id, client_order_id) WHERE client_order_id <> ''`)
	// 为 exchange_id + exchange_trade_id 创建唯一复合索引
	s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_fills_exchange_unique ON trader_fills(exchange_id, exchange_trade_id)`)

	return nil
}

// CreateOrder 创建订单记录
func (s *OrderStore) CreateOrder(order *TraderOrder) error {
	// 检查订单是否已存在
	existing, err := s.GetOrderByExchangeID(order.ExchangeID, order.ExchangeOrderID)
	if err != nil {
		return fmt.Errorf("failed to check existing order: %w", err)
	}
	if existing != nil {
		order.ID = existing.ID
		order.CreatedAt = existing.CreatedAt
		order.UpdatedAt = existing.UpdatedAt
		return nil
	}

	return s.db.Create(order).Error
}

// UpdateOrderStatus 更新订单状态
func (s *OrderStore) UpdateOrderStatus(id int64, status string, filledQty, avgPrice, commission float64) error {
	var existing TraderOrder
	if err := s.db.First(&existing, id).Error; err != nil {
		return fmt.Errorf("failed to load order before status update: %w", err)
	}
	if err := validateOrderTransition(existing.Status, status, existing.FilledQuantity, filledQty); err != nil {
		return err
	}
	status = tradingdomain.ParseOrderState(status).String()
	updates := map[string]any{
		"status":          status,
		"filled_quantity": filledQty,
		"avg_fill_price":  avgPrice,
		"commission":      commission,
		"updated_at":      time.Now().UTC().UnixMilli(),
	}

	if status == "FILLED" {
		updates["filled_at"] = time.Now().UTC().UnixMilli()
	}

	return s.db.Model(&TraderOrder{}).Where("id = ?", id).Updates(updates).Error
}

// CreateFill 创建成交记录
func (s *OrderStore) CreateFill(fill *TraderFill) error {
	// 检查成交记录是否已存在
	existing, err := s.GetFillByExchangeTradeID(fill.ExchangeID, fill.ExchangeTradeID)
	if err != nil {
		return fmt.Errorf("failed to check existing fill: %w", err)
	}
	if existing != nil {
		fill.ID = existing.ID
		fill.CreatedAt = existing.CreatedAt
		return nil
	}

	return s.db.Create(fill).Error
}

// GetFillByExchangeTradeID 按交易所成交 ID 获取成交记录
func (s *OrderStore) GetFillByExchangeTradeID(exchangeID, exchangeTradeID string) (*TraderFill, error) {
	var fill TraderFill
	err := s.db.Where("exchange_id = ? AND exchange_trade_id = ?", exchangeID, exchangeTradeID).First(&fill).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get fill: %w", err)
	}
	return &fill, nil
}

// GetOrderByExchangeID 按交易所订单 ID 获取订单
func (s *OrderStore) GetOrderByExchangeID(exchangeID, exchangeOrderID string) (*TraderOrder, error) {
	var order TraderOrder
	err := s.db.Where("exchange_id = ? AND exchange_order_id = ?", exchangeID, exchangeOrderID).First(&order).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get order: %w", err)
	}
	return &order, nil
}

// GetOrderByClientOrderID 返回幂等键对应的订单记录。客户端订单号在交易员范围内唯一。
func (s *OrderStore) GetOrderByClientOrderID(traderID, clientOrderID string) (*TraderOrder, error) {
	if clientOrderID == "" {
		return nil, nil
	}
	var order TraderOrder
	err := s.db.Where("trader_id = ? AND client_order_id = ?", traderID, clientOrderID).First(&order).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get order by client order ID: %w", err)
	}
	return &order, nil
}

// UpdateOrderReceipt 将交易所回执归约到提交前持久化的订单记录。
func (s *OrderStore) UpdateOrderReceipt(traderID, clientOrderID, exchangeOrderID, status string, filledQty, avgPrice, commission float64) error {
	existing, err := s.GetOrderByClientOrderID(traderID, clientOrderID)
	if err != nil {
		return err
	}
	if existing == nil {
		return fmt.Errorf("order with client order ID %s not found", clientOrderID)
	}
	if err := validateOrderTransition(existing.Status, status, existing.FilledQuantity, filledQty); err != nil {
		return err
	}
	status = tradingdomain.ParseOrderState(status).String()
	now := time.Now().UTC().UnixMilli()
	updates := map[string]any{
		"status": status, "filled_quantity": filledQty, "avg_fill_price": avgPrice,
		"commission": commission, "updated_at": now,
	}
	if exchangeOrderID != "" {
		updates["exchange_order_id"] = exchangeOrderID
	}
	if status == "FILLED" {
		updates["filled_at"] = now
	}
	result := s.db.Model(&TraderOrder{}).Where("trader_id = ? AND client_order_id = ?", traderID, clientOrderID).Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("failed to update order receipt: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("order with client order ID %s not found", clientOrderID)
	}
	return nil
}

func validateOrderTransition(currentStatus, nextStatus string, currentFilled, nextFilled float64) error {
	current := tradingdomain.ParseOrderState(currentStatus)
	next := tradingdomain.ParseOrderState(nextStatus)
	if _, err := tradingdomain.TransitionOrder(current, next); err != nil {
		return fmt.Errorf("invalid persisted order transition from %s to %s: %w", current, next, err)
	}
	if decimal.NewFromFloat(nextFilled).LessThan(decimal.NewFromFloat(currentFilled)) {
		return fmt.Errorf("persisted filled quantity cannot regress from %v to %v", currentFilled, nextFilled)
	}
	return nil
}

// GetTraderOrders 获取交易员的订单列表
func (s *OrderStore) GetTraderOrders(traderID string, limit int) ([]*TraderOrder, error) {
	var orders []*TraderOrder
	err := s.db.Where("trader_id = ?", traderID).
		Order("created_at DESC").
		Limit(limit).
		Find(&orders).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query orders: %w", err)
	}
	return orders, nil
}

// GetTraderOrdersFiltered 获取交易员订单列表，可按 symbol 和 status 筛选
func (s *OrderStore) GetTraderOrdersFiltered(traderID string, symbol string, status string, limit int) ([]*TraderOrder, error) {
	var orders []*TraderOrder
	query := s.db.Where("trader_id = ?", traderID)

	if symbol != "" {
		query = query.Where("symbol = ?", symbol)
	}
	if status != "" {
		query = query.Where("status = ?", status)
	}

	err := query.Order("created_at DESC").
		Limit(limit).
		Find(&orders).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query orders: %w", err)
	}
	return orders, nil
}

// openOrderStatuses 是「未完结」的订单状态集合：这些订单尚未到达终态，
// 若长时间停留说明同步未推进或成交未回写。
var openOrderStatuses = []string{"NEW", "PARTIALLY_FILLED", "PENDING_CONFIRMATION", "SUBMITTED"}

// OpenOrderSummary 汇总交易员未完结订单的数量与最老订单年龄。
type OpenOrderSummary struct {
	Count       int   `gorm:"column:cnt" json:"count"`
	OldestAgeMs int64 `gorm:"column:oldest_age_ms" json:"oldest_age_ms"`
}

// GetOpenOrderSummary 统计交易员未完结订单数量，以及其中最老订单的年龄（毫秒）。
// 最老订单年龄是「订单卡住」的直接证据：正常成交会在数秒内离开未完结状态。
func (s *OrderStore) GetOpenOrderSummary(traderID string) (OpenOrderSummary, error) {
	var summary OpenOrderSummary
	var oldestCreatedAt int64
	err := s.db.Model(&TraderOrder{}).
		Where("trader_id = ? AND status IN ?", traderID, openOrderStatuses).
		Select("COUNT(*) AS cnt, COALESCE(MIN(created_at), 0) AS oldest_created_at").
		Row().Scan(&summary.Count, &oldestCreatedAt)
	if err != nil {
		return OpenOrderSummary{}, fmt.Errorf("failed to summarize open orders: %w", err)
	}
	if oldestCreatedAt > 0 {
		summary.OldestAgeMs = time.Now().UnixMilli() - oldestCreatedAt
		if summary.OldestAgeMs < 0 {
			summary.OldestAgeMs = 0
		}
	}
	return summary, nil
}

// GetOrderFills 获取指定订单的成交记录。traderID 参数
// 限定连接范围，使调用方无法读取不属于其交易员的
// 订单成交记录（IDOR 边界）。仅已核验所有权的可信内部调用方
// 才可传入空 traderID。
func (s *OrderStore) GetOrderFills(traderID string, orderID int64) ([]*TraderFill, error) {
	q := s.db.Where("order_id = ?", orderID)
	if traderID != "" {
		q = q.Where("trader_id = ?", traderID)
	}
	var fills []*TraderFill
	err := q.Order("created_at ASC").Find(&fills).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query fills: %w", err)
	}
	return fills, nil
}

// TraderOrderStats 是订单统计摘要。
type TraderOrderStats struct {
	TotalOrders     int     `json:"total_orders"`
	FilledOrders    int     `json:"filled_orders"`
	CanceledOrders  int     `json:"canceled_orders"`
	TotalCommission float64 `json:"total_commission"`
	TotalVolume     float64 `json:"total_volume"`
}

// GetTraderOrderStats 获取交易员的订单统计
func (s *OrderStore) GetTraderOrderStats(traderID string) (TraderOrderStats, error) {
	type result struct {
		TotalOrders     int
		FilledOrders    int
		CanceledOrders  int
		TotalCommission float64
		TotalVolume     float64
	}
	var r result

	err := s.db.Model(&TraderOrder{}).
		Select(`COUNT(*) as total_orders,
				SUM(CASE WHEN status = 'FILLED' THEN 1 ELSE 0 END) as filled_orders,
				SUM(CASE WHEN status = 'CANCELED' THEN 1 ELSE 0 END) as canceled_orders,
				SUM(commission) as total_commission,
				SUM(filled_quantity * avg_fill_price) as total_volume`).
		Where("trader_id = ?", traderID).
		Scan(&r).Error
	if err != nil {
		return TraderOrderStats{}, fmt.Errorf("failed to get order stats: %w", err)
	}

	return TraderOrderStats{
		TotalOrders: r.TotalOrders, FilledOrders: r.FilledOrders, CanceledOrders: r.CanceledOrders,
		TotalCommission: r.TotalCommission, TotalVolume: r.TotalVolume,
	}, nil
}

// CleanupDuplicateOrders 清理重复的订单记录
func (s *OrderStore) CleanupDuplicateOrders() (int, error) {
	result := s.db.Exec(`
		DELETE FROM trader_orders
		WHERE id NOT IN (
			SELECT MIN(id)
			FROM trader_orders
			GROUP BY exchange_id, exchange_order_id
		)
	`)
	if result.Error != nil {
		return 0, fmt.Errorf("failed to cleanup duplicate orders: %w", result.Error)
	}
	return int(result.RowsAffected), nil
}

// CleanupDuplicateFills 清理重复的成交记录
func (s *OrderStore) CleanupDuplicateFills() (int, error) {
	result := s.db.Exec(`
		DELETE FROM trader_fills
		WHERE id NOT IN (
			SELECT MIN(id)
			FROM trader_fills
			GROUP BY exchange_id, exchange_trade_id
		)
	`)
	if result.Error != nil {
		return 0, fmt.Errorf("failed to cleanup duplicate fills: %w", result.Error)
	}
	return int(result.RowsAffected), nil
}

// GetDuplicateOrdersCount 获取重复订单数量
func (s *OrderStore) GetDuplicateOrdersCount() (int, error) {
	var total, distinct int64
	s.db.Model(&TraderOrder{}).Count(&total)

	// 统计不同组合的数量
	var distinctResult struct{ Count int64 }
	s.db.Model(&TraderOrder{}).
		Select("COUNT(DISTINCT exchange_id || ',' || exchange_order_id) as count").
		Scan(&distinctResult)
	distinct = distinctResult.Count

	return int(total - distinct), nil
}

// GetDuplicateFillsCount 获取重复成交记录数量
func (s *OrderStore) GetDuplicateFillsCount() (int, error) {
	var total, distinct int64
	s.db.Model(&TraderFill{}).Count(&total)

	var distinctResult struct{ Count int64 }
	s.db.Model(&TraderFill{}).
		Select("COUNT(DISTINCT exchange_id || ',' || exchange_trade_id) as count").
		Scan(&distinctResult)
	distinct = distinctResult.Count

	return int(total - distinct), nil
}

// GetMaxTradeIDsByExchange 返回指定交易所每个 symbol 的最大成交 ID
func (s *OrderStore) GetMaxTradeIDsByExchange(exchangeID string) (map[string]int64, error) {
	type symbolTradeID struct {
		Symbol          string
		ExchangeTradeID string
	}
	var results []symbolTradeID

	// 按 symbol 分组查询所有成交 ID，在 Go 中求最大值，避免数据库特有的 CAST 问题
	// （PostgreSQL INTEGER 为 32 位，无法容纳大于 21 亿的 Binance 成交 ID）
	err := s.db.Model(&TraderFill{}).
		Select("symbol, exchange_trade_id").
		Where("exchange_id = ? AND exchange_trade_id != ''", exchangeID).
		Find(&results).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query trade IDs: %w", err)
	}

	// 在 Go 中查找每个 symbol 的最大成交 ID（正确处理 64 位整数）
	result := make(map[string]int64)
	for _, r := range results {
		tradeID, err := strconv.ParseInt(r.ExchangeTradeID, 10, 64)
		if err != nil {
			continue // 跳过非数字成交 ID
		}
		if tradeID > result[r.Symbol] {
			result[r.Symbol] = tradeID
		}
	}

	return result, nil
}

// GetLastFillTimeByExchange 返回指定交易所最近一次成交时间（Unix 毫秒）
// 用于服务重启后恢复同步状态
func (s *OrderStore) GetLastFillTimeByExchange(exchangeID string) (int64, error) {
	var fill TraderFill
	err := s.db.Where("exchange_id = ?", exchangeID).
		Order("created_at DESC").
		First(&fill).Error
	if err != nil {
		return 0, err
	}
	return fill.CreatedAt, nil
}

// GetRecentFillSymbolsByExchange 返回自给定时间（Unix 毫秒）以来有成交的不同 symbol
func (s *OrderStore) GetRecentFillSymbolsByExchange(exchangeID string, sinceMs int64) ([]string, error) {
	var symbols []string
	err := s.db.Model(&TraderFill{}).
		Select("DISTINCT symbol").
		Where("exchange_id = ? AND created_at >= ?", exchangeID, sinceMs).
		Pluck("symbol", &symbols).Error
	if err != nil {
		return nil, err
	}
	return symbols, nil
}
