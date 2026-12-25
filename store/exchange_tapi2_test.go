package store

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIndodaxTAPI2CredentialsAreIndependentAndPersisted(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "exchange.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	id, err := st.Exchange().Create("user-1", "indodax", "Spot", true, "v1-key", "v1-secret", "", false, "", false, "", "", "", "", "", "", 0)
	require.NoError(t, err)
	require.NoError(t, st.Exchange().SetIndodaxTAPI2Credentials("user-1", id, "tapi2-key", "tapi2-secret"))
	cfg, err := st.Exchange().GetByID("user-1", id)
	require.NoError(t, err)
	require.Equal(t, "v1-key", string(cfg.APIKey), "TAPI v1 key stays available")
	require.Equal(t, "v1-secret", string(cfg.SecretKey))
	require.Equal(t, "tapi2-key", string(cfg.IndodaxTAPI2APIKey))
	require.Equal(t, "tapi2-secret", string(cfg.IndodaxTAPI2SecretKey))

	require.NoError(t, st.Exchange().SetIndodaxTAPI2Credentials("user-1", id, "tapi2-key-2", "tapi2-secret-2"))
	cfg, err = st.Exchange().GetByID("user-1", id)
	require.NoError(t, err)
	require.Equal(t, "tapi2-key-2", string(cfg.IndodaxTAPI2APIKey))
	require.Equal(t, "v1-key", string(cfg.APIKey), "rotating TAPI v2 does not replace trading credentials")
	require.Error(t, st.Exchange().SetIndodaxTAPI2Credentials("user-2", id, "x", "y"))
}
