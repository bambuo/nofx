package bybit

import (
	"testing"

	bybit "github.com/bybit-exchange/bybit.go.api"
	"github.com/stretchr/testify/require"
)

func TestOpenAcknowledgementIncludesSubmittedQuantity(t *testing.T) {
	trader := &BybitTrader{}
	result, err := trader.parseOpenOrderResult(&bybit.ServerResponse{RetCode: 0, Result: map[string]any{"orderId": "abc"}}, "0.350")
	require.NoError(t, err)
	require.Equal(t, "abc", result["orderId"])
	require.Equal(t, "NEW", result["status"])
	require.Equal(t, 0.35, result["quantity"])
	_, err = trader.parseOpenOrderResult(&bybit.ServerResponse{RetCode: 0, Result: map[string]any{"orderId": "abc"}}, "0")
	require.Error(t, err)
}
