package utils

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestParseAESKeyFormats(t *testing.T) {
	key := bytes.Repeat([]byte{251, 255}, 16)
	ciphertext, err := EncryptAESGCM("stored", key)
	require.NoError(t, err)
	values := []string{hex.EncodeToString(key)}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		values = append(values, enc.EncodeToString(key))
	}
	for _, value := range values {
		t.Setenv("SYSTEM_AES_KEY", value)
		plain, err := DecryptStoredSecret(ciphertext)
		require.NoError(t, err)
		require.Equal(t, "stored", plain)
	}
	for _, bad := range []string{strings.Repeat("!", 64), strings.Repeat("Z", 31), strings.Repeat("A", 42) + "B=", strings.Repeat("A", 44)} {
		_, err := ParseAESKey(bad)
		require.Error(t, err)
		require.NotContains(t, err.Error(), bad)
	}
	raw := strings.Repeat("f", 32)
	got, err := ParseAESKey(raw)
	require.NoError(t, err)
	require.Equal(t, []byte(raw), got)
	got, err = ParseAESKey("")
	require.NoError(t, err)
	require.Nil(t, got)
}
func TestUsesRandomJWTSecret(t *testing.T) {
	for _, s := range []string{"", "  ", " weknora-jwt-secret ", " CHANGE-ME-jwt-secret"} {
		require.True(t, UsesRandomJWTSecret(s))
	}
	require.False(t, UsesRandomJWTSecret(" deployment-value "))
}
