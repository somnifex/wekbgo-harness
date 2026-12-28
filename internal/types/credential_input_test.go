package types

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestExplicitDataSourceCredentials(t *testing.T) {
	withAESKey(t, testAESKey32)
	cfg := DataSourceConfig{Credentials: map[string]any{"nested": []any{map[string]any{"token": "enc:v1:sample"}, true, 4.0}}}
	raw, err := cfg.WithNewCredentials()
	require.NoError(t, err)
	require.NotContains(t, string(raw), "sample")
	ds := DataSource{Config: raw}
	got, err := ds.ConnectorConfig()
	require.NoError(t, err)
	require.Equal(t, cfg.Credentials, got.Credentials)
	withAESKey(t, "")
	_, err = cfg.WithNewCredentials()
	require.Error(t, err)
	_, err = ds.ConnectorConfig()
	require.Error(t, err)
	merged, err := PreserveDataSourceCredentials(raw, JSON(`{"CREDENTIALS":{"key":"input"},"settings":{}}`))
	require.NoError(t, err)
	require.NotContains(t, string(merged), "input")
	require.Contains(t, string(merged), "enc:v1:")
}
func TestStorageBackendSecretWithPrefix(t *testing.T) {
	withAESKey(t, testAESKey32)
	cfg := StorageBackendConfig{AccessKeyID: "enc:v1:sample", SecretAccessKey: "original"}.NewSecrets()
	raw, err := cfg.Value()
	require.NoError(t, err)
	require.NotContains(t, string(raw.([]byte)), "sample")
	var read StorageBackendConfig
	require.NoError(t, read.Scan(raw))
	updated := StorageBackendConfig{AccessKeyID: RedactedSecretPlaceholder, SecretAccessKey: "changed"}.NewSecrets().MergeSecrets(read)
	raw, err = updated.Value()
	require.NoError(t, err)
	require.NoError(t, read.Scan(raw))
	require.Equal(t, cfg.AccessKeyID, read.AccessKeyID)
	require.Equal(t, "changed", read.SecretAccessKey)
	withAESKey(t, "")
	_, err = cfg.Value()
	require.Error(t, err)
}
