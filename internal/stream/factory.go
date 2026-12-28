package stream

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/somnifex/wekbgo/internal/types/interfaces"
)

// 流管理器类型
const (
	TypeMemory = "memory"
	TypeRedis  = "redis"
)

// NewStreamManager 创建流管理器
func NewStreamManager() (interfaces.StreamManager, error) {
	addr := strings.TrimSpace(os.Getenv("REDIS_ADDR"))
	if addr == "" {
		return NewMemoryStreamManager(), nil
	}
	switch strings.TrimSpace(os.Getenv("STREAM_MANAGER_TYPE")) {
	case TypeMemory:
		return NewMemoryStreamManager(), nil
	case TypeRedis, "":
		db, err := strconv.Atoi(os.Getenv("REDIS_DB"))
		if err != nil {
			db = 1
		}
		// Default 1h. Live-run keys are refreshed while the turn is still
		// streaming (AppendEvent / GetEvents / steer writes), so a run that
		// lasts longer than this TTL does not look idle to /steer.
		ttl := time.Hour
		return NewRedisStreamManager(
			addr,
			os.Getenv("REDIS_USERNAME"),
			os.Getenv("REDIS_PASSWORD"),
			db,
			os.Getenv("REDIS_PREFIX"),
			ttl,
		)
	default:
		return nil, fmt.Errorf("unsupported STREAM_MANAGER_TYPE")
	}
}
