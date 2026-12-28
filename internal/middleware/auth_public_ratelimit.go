package middleware

import (
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	apperrors "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/ratelimit"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
)

// NewClosureLimiter isolates verification attempts per deployment and IP.
func NewClosureLimiter(client *redis.Client, cleaner interfaces.ResourceCleaner) *ratelimit.Limiter {
	prefix := "wekbgo:auth:close:verify:" + strings.TrimSpace(os.Getenv("WEKBGO_REDIS_NAMESPACE")) + ":"
	limiter := ratelimit.New(client, prefix, time.Minute, "")
	stop := make(chan struct{})
	cleaner.RegisterWithName("ClosureLimiter", func() error { close(stop); return nil })
	go limiter.StartCleanup(stop)
	return limiter
}

func PublicAuthRateLimit(limiter *ratelimit.Limiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		ip := c.ClientIP()
		if ip == "" {
			ip = "_unknown_"
		}
		if !limiter.Allow(c.Request.Context(), ip, 30) {
			c.Error(&apperrors.AppError{
				Code:     apperrors.ErrTooManyRequests,
				Message:  "too many requests; please retry shortly",
				HTTPCode: http.StatusTooManyRequests,
			})
			c.Abort()
			return
		}
		c.Next()
	}
}
