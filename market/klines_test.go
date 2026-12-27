package market

import (
	"context"
	"errors"
	"strings"
	"testing"

	"nofx/provider/coinank/coinank_enum"

	"github.com/stretchr/testify/require"
)

func TestParseCoinAnkInterval(t *testing.T) {
	cases := map[string]coinank_enum.Interval{
		"1s":  coinank_enum.Second1,
		"5s":  coinank_enum.Second5,
		"10s": coinank_enum.Second10,
		"30s": coinank_enum.Second30,
		"1m":  coinank_enum.Minute1,
		"3m":  coinank_enum.Minute3,
		"5m":  coinank_enum.Minute5,
		"10m": coinank_enum.Minute10,
		"15m": coinank_enum.Minute15,
		"30m": coinank_enum.Minute30,
		"1h":  coinank_enum.Hour1,
		"2h":  coinank_enum.Hour2,
		"4h":  coinank_enum.Hour4,
		"6h":  coinank_enum.Hour6,
		"8h":  coinank_enum.Hour8,
		"12h": coinank_enum.Hour12,
		"1d":  coinank_enum.Day1,
		"3d":  coinank_enum.Day3,
		"1w":  coinank_enum.Week1,
		"1M":  coinank_enum.Month1,
	}
	for input, want := range cases {
		got, err := parseCoinAnkInterval(input)
		require.NoError(t, err, input)
		require.Equal(t, want, got, input)
	}
	for _, bad := range []string{"", "2h30m", "1y", "15M"} {
		_, err := parseCoinAnkInterval(bad)
		require.Error(t, err, bad)
		require.True(t, strings.Contains(err.Error(), "unsupported interval"), bad)
	}
}

func TestCoinAnkExchangeMapping(t *testing.T) {
	cases := []struct {
		exchange string
		want     coinank_enum.Exchange
	}{
		{"binance", coinank_enum.Binance},
		{"BYBIT", coinank_enum.Bybit},
		{"okx", coinank_enum.Okex},
		{"bitget", coinank_enum.Bitget},
		{"gate", coinank_enum.Gate},
		{"hyperliquid", coinank_enum.Hyperliquid},
		{"aster", coinank_enum.Aster},
		{"lighter", coinank_enum.Binance}, // 无直接支持，回退 Binance
		{"kucoin", coinank_enum.Binance},  // 无直接支持，回退 Binance
		{"unknown-exchange", coinank_enum.Binance},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, coinAnkExchange(tc.exchange, false), tc.exchange)
		require.Equal(t, tc.want, coinAnkExchange(tc.exchange, true), tc.exchange)
	}
}

func TestCoinAnkAPIKlineSymbol(t *testing.T) {
	require.Equal(t, "BTC-USDT-SWAP", coinAnkAPIKlineSymbol("BTCUSDT", coinank_enum.Okex))
	require.Equal(t, "ETH-USDT-SWAP", coinAnkAPIKlineSymbol("ETHUSDT", coinank_enum.Okex))
	// 非 USDT 结尾不转换
	require.Equal(t, "BTCUSDC", coinAnkAPIKlineSymbol("BTCUSDC", coinank_enum.Okex))
	// 非 OKX 交易所保持原样
	require.Equal(t, "BTCUSDT", coinAnkAPIKlineSymbol("BTCUSDT", coinank_enum.Binance))
}

func TestGetKlinesRejectsUnsupportedInterval(t *testing.T) {
	_, err := GetKlines(context.Background(), "BTCUSDT", "2h30m", "binance", 10)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported interval for coinank")
}

func TestGetKlinesPropagatesCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := GetKlines(ctx, "BTCUSDT", "15m", "binance", 10)
	require.Error(t, err)
	require.True(t, errors.Is(err, context.Canceled), "错误应保留 context.Canceled: %v", err)
}
