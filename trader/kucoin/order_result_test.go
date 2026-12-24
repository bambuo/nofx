package kucoin

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLotsAndFillsRespectRiskQuantity(t *testing.T) {
	lots, err := floorLots(0.39, 0.1)
	require.NoError(t, err)
	require.Equal(t, int64(3), lots)
	_, err = floorLots(0.09, 0.1)
	require.Error(t, err)
	qty, err := baseDealQuantity(3, 0.1)
	require.NoError(t, err)
	require.InDelta(t, 0.3, qty, 1e-12)
	_, err = baseDealQuantity(-1, 0.1)
	require.Error(t, err)
}
