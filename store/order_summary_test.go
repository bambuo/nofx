package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGetOpenOrderSummary(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "orders.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	nowMs := time.Now().UnixMilli()
	// 两笔未完结订单（NEW / PARTIALLY_FILLED），其中一笔是 5 分钟前的。
	require.NoError(t, st.GormDB().Create(&TraderOrder{
		TraderID: "tr-1", ExchangeID: "ex-1", ExchangeType: "binance",
		ExchangeOrderID: "o-1", Symbol: "BTCUSDT", Side: "BUY", Type: "LIMIT",
		Quantity: 1, Price: 100, Status: "NEW",
		CreatedAt: nowMs - 5*60*1000, UpdatedAt: nowMs - 5*60*1000,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderOrder{
		TraderID: "tr-1", ExchangeID: "ex-1", ExchangeType: "binance",
		ExchangeOrderID: "o-2", Symbol: "ETHUSDT", Side: "BUY", Type: "LIMIT",
		Quantity: 1, Price: 100, Status: "PARTIALLY_FILLED",
		CreatedAt: nowMs - 60*1000, UpdatedAt: nowMs - 60*1000,
	}).Error)
	// 已成交订单不计入未完结统计。
	require.NoError(t, st.GormDB().Create(&TraderOrder{
		TraderID: "tr-1", ExchangeID: "ex-1", ExchangeType: "binance",
		ExchangeOrderID: "o-3", Symbol: "SOLUSDT", Side: "BUY", Type: "LIMIT",
		Quantity: 1, Price: 100, Status: "FILLED",
		CreatedAt: nowMs - 10*60*1000, UpdatedAt: nowMs - 10*60*1000,
	}).Error)
	// 其他交易员的订单不计入。
	require.NoError(t, st.GormDB().Create(&TraderOrder{
		TraderID: "tr-2", ExchangeID: "ex-1", ExchangeType: "binance",
		ExchangeOrderID: "o-4", Symbol: "SOLUSDT", Side: "BUY", Type: "LIMIT",
		Quantity: 1, Price: 100, Status: "NEW",
		CreatedAt: nowMs - 30*60*1000, UpdatedAt: nowMs - 30*60*1000,
	}).Error)

	summary, err := st.Order().GetOpenOrderSummary("tr-1")
	require.NoError(t, err)
	require.Equal(t, 2, summary.Count, "只有未完结订单计入")
	require.Greater(t, summary.OldestAgeMs, int64(4*60*1000), "最老订单年龄应反映 5 分钟前的挂单")
	require.Less(t, summary.OldestAgeMs, int64(10*60*1000))

	empty, err := st.Order().GetOpenOrderSummary("tr-none")
	require.NoError(t, err)
	require.Equal(t, 0, empty.Count)
	require.Equal(t, int64(0), empty.OldestAgeMs)
}
