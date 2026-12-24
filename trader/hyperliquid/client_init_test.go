package hyperliquid

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

func TestExchangeClientMetadataFailure(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	for _, failed := range []string{"meta", "spotMeta"} {
		t.Run(failed, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Type string `json:"type"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				if req.Type == failed {
					http.Error(w, failed+" unavailable", http.StatusServiceUnavailable)
					return
				}
				if req.Type != "meta" {
					t.Errorf("unexpected request %q", req.Type)
				}
				w.Write([]byte(`{"universe":[],"marginTables":[]}`))
			}))
			defer server.Close()
			exchange, err := newExchangeClient(t.Context(), key, server.URL, crypto.PubkeyToAddress(key.PublicKey).Hex())
			require.Nil(t, exchange)
			require.ErrorContains(t, err, "Hyperliquid API is temporarily unavailable")
			require.ErrorContains(t, err, failed+" unavailable")
			require.NotNil(t, errors.Unwrap(err))
		})
	}
}
