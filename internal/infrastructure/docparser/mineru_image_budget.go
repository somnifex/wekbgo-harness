package docparser

import (
	"context"
	"os"
	"strconv"
	"strings"

	"github.com/somnifex/wekbgo/internal/logger"
)

const (
	mineruMaxImageBytesEnv    = "WEKBGO_MINERU_MAX_IMAGE_BYTES"
	mineruMaxZipBytesEnv      = "WEKBGO_MINERU_MAX_ZIP_BYTES"
	mineruMaxZipEntryBytesEnv = "WEKBGO_MINERU_MAX_ZIP_ENTRY_BYTES"
)

func minerUMaxImageBytes() int64 {
	return minerUByteLimit(mineruMaxImageBytesEnv, maxZipImagesTotalBytes)
}
func minerUMaxZipBytes() int64 { return minerUByteLimit(mineruMaxZipBytesEnv, maxResultPackageBytes) }
func minerUMaxZipEntryBytes() int64 {
	return minerUByteLimit(mineruMaxZipEntryBytesEnv, maxZipEntryBytes)
}

func minerUByteLimit(key string, fallback int64) int64 {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}

	limit, err := strconv.ParseInt(value, 10, 64)
	if err != nil || limit <= 0 {
		logger.Warnf(context.Background(), "Invalid %s %q; using %d bytes",
			key, value, fallback)
		return fallback
	}
	return limit
}
