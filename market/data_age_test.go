package market

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDataAgeUsesLatestCandle(t *testing.T) {
	now := time.Now().UTC()
	nowMs := now.UnixMilli()

	data := &Data{
		TimeframeData: map[string]*TimeframeSeriesData{
			"5m": {Klines: []KlineBar{{Time: nowMs - 120_000}, {Time: nowMs - 60_000}}},
			"1h": {Klines: []KlineBar{{Time: nowMs - 3_600_000}}},
		},
	}
	require.InDelta(t, float64(time.Minute), float64(data.Age(now)), float64(time.Second), "年龄取所有周期中最新的 K 线")
	require.Equal(t, nowMs-60_000, data.LatestCandleTime().UnixMilli())
}

func TestDataAgeUnknownWithoutCandles(t *testing.T) {
	now := time.Now().UTC()
	require.Equal(t, time.Duration(0), (&Data{}).Age(now))
	require.True(t, (&Data{}).LatestCandleTime().IsZero())

	// 未来时间戳（时钟漂移）不应产生负年龄。
	future := &Data{TimeframeData: map[string]*TimeframeSeriesData{
		"5m": {Klines: []KlineBar{{Time: now.Add(time.Hour).UnixMilli()}}},
	}}
	require.Equal(t, time.Duration(0), future.Age(now))
}
