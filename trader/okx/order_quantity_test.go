package okx

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestOKXDecimalContractConversion(t *testing.T) {
	qty, err := baseQuantity("3", 0.1)
	require.NoError(t, err)
	require.Equal(t, 0.3, qty)
	qty, err = baseQuantity("0.03", 0.001)
	require.NoError(t, err)
	require.Equal(t, 0.00003, qty)
	_, err = baseQuantity("bad", 0.1)
	require.Error(t, err)
	_, err = baseQuantity("3", 0)
	require.Error(t, err)
}

func TestOKXFormatSizeNeverRoundsUp(t *testing.T) {
	trader := &OKXTrader{}
	require.Equal(t, "3", trader.formatSize(3.9, &OKXInstrument{LotSz: 1}))
	require.Equal(t, "3.9", trader.formatSize(3.9, &OKXInstrument{LotSz: 0.1}))
	require.Equal(t, "3", trader.formatSize(2.9999999999999996, &OKXInstrument{LotSz: 1}))
	require.Equal(t, "0", trader.formatSize(-1, &OKXInstrument{LotSz: 1}))
}
