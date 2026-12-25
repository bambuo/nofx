package hyperliquid

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

type metadataTestTransport func(*http.Request) (*http.Response, error)

func (f metadataTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestExchangeClientMetadataFailure(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	for _, failed := range []string{"meta", "spotMeta"} {
		t.Run(failed, func(t *testing.T) {
			transport := metadataTestTransport(func(r *http.Request) (*http.Response, error) {
				var request struct {
					Type string `json:"type"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return nil, err
				}
				if request.Type == failed {
					return &http.Response{
						StatusCode: http.StatusServiceUnavailable,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(failed + " unavailable")),
					}, nil
				}
				payload := `{}`
				if request.Type == "meta" {
					payload = `{"universe":[],"marginTables":[]}`
				} else if request.Type == "spotMeta" {
					payload = `{"universe":[],"tokens":[]}`
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(payload)),
				}, nil
			})
			originalTransport := http.DefaultTransport
			http.DefaultTransport = transport
			defer func() { http.DefaultTransport = originalTransport }()
			exchange, err := newExchangeClient(t.Context(), key, "http://hyperliquid.test", crypto.PubkeyToAddress(key.PublicKey).Hex())
			require.Nil(t, exchange)
			require.ErrorContains(t, err, "Hyperliquid API is temporarily unavailable")
			require.ErrorContains(t, err, failed+" unavailable")
			require.NotNil(t, errors.Unwrap(err))
		})
	}
}
