package utils

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/somnifex/wekbgo/internal/storagepath"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// presignPath is the URL path for presigned file access.
	presignPath       = "/api/v1/files/presigned"
	presignDefaultTTL = 2 * time.Hour
)

// SystemHMACKey returns the deployment-wide HMAC key derived from
// SYSTEM_SIGNING_KEY (falling back to SYSTEM_AES_KEY for existing deployments),
// or nil when unset, too short, or a known example value.
// Callers must treat nil as "this deployment cannot sign", not as an empty key.
func SystemHMACKey() []byte {
	key := os.Getenv("SYSTEM_SIGNING_KEY")
	if key == "" {
		key = os.Getenv("SYSTEM_AES_KEY")
	}
	if len(key) < 16 || key == "weknora-system-aes-key-32bytes!!" || key == "your-32-byte-long-encryption-key!" {
		return nil
	}
	return []byte(key)
}

// getPresignKey returns the HMAC key derived from SYSTEM_AES_KEY.
// Returns nil if the key is not configured or invalid.
func getPresignKey() []byte {
	return SystemHMACKey()
}

// signPayload computes HMAC-SHA256 over the canonical payload string.
func signPayload(key []byte, filePath string, expires int64) string {
	payload := fmt.Sprintf("file_path=%s&expires=%d", filePath, expires)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignFileURL generates a presigned HTTP URL for accessing a storage file.
// baseURL is the external URL of the WeKBGo instance (e.g. "https://wekbgo.example.com").
// filePath is the provider:// storage path (e.g. "local://1/abc/img.png").
// ttl is how long the URL remains valid (0 uses the default presignDefaultTTL).
//
// Returns ("", error) if the signing key is not configured.
func SignFileURL(baseURL, filePath string, ttl time.Duration) (string, error) {
	if err := ValidateKBScopedStoragePath(filePath); err != nil {
		return "", err
	}
	key := getPresignKey()
	if key == nil {
		return "", fmt.Errorf("presign: SYSTEM_AES_KEY not configured")
	}
	if ttl <= 0 {
		ttl = presignDefaultTTL
	}
	expires := time.Now().Add(ttl).Unix()
	sig := signPayload(key, filePath, expires)

	u, err := url.Parse(strings.TrimRight(baseURL, "/") + presignPath)
	if err != nil {
		return "", fmt.Errorf("presign: invalid base URL: %w", err)
	}
	q := u.Query()
	q.Set("file_path", filePath)
	q.Set("expires", strconv.FormatInt(expires, 10))
	q.Set("sig", sig)
	u.RawQuery = q.Encode()

	return u.String(), nil
}

// VerifyFileURLSig checks the HMAC signature and expiry of a presigned URL.
// Returns true only if the signature is valid and the URL has not expired.
func VerifyFileURLSig(filePath string, expiresStr, sig string) bool {
	if ValidateKBScopedStoragePath(filePath) != nil {
		return false
	}
	key := getPresignKey()
	if key == nil {
		return false
	}

	expires, err := strconv.ParseInt(expiresStr, 10, 64)
	if err != nil {
		return false
	}

	// Check expiry.
	if time.Now().Unix() > expires {
		return false
	}

	// Verify signature.
	expected := signPayload(key, filePath, expires)
	return hmac.Equal([]byte(expected), []byte(sig))
}

func ValidateKBScopedStoragePath(filePath string) error {
	if !storagepath.ValidObject(filePath) {
		return fmt.Errorf("invalid storage path")
	}
	return nil
}
