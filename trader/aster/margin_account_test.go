package aster

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMarginAccountRequiresSeparateUSDTValues(t *testing.T) {
	body := `{"totalInitialMargin":"0","assets":[{"asset":"USDT","marginBalance":"100","positionInitialMargin":"20","openOrderInitialMargin":"7","availableBalance":"70"}]}`
	snapshot, err := parseMarginAccount([]byte(body))
	require.NoError(t, err)
	require.True(t, snapshot.MarginUsedKnown)
	require.Equal(t, "27", snapshot.MarginUsed.Amount().String())
	for _, invalid := range []string{
		strings.Replace(body, `"openOrderInitialMargin":"7"`, `"openOrderInitialMargin":null`, 1),
		strings.Replace(body, `"USDT"`, `"USDC"`, 1),
	} {
		_, err := parseMarginAccount([]byte(invalid))
		require.Error(t, err)
	}
}
