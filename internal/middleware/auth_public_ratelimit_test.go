package middleware

import (
	"context"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"testing"
)

type testClosureCleanup struct {
	interfaces.ResourceCleaner
	t *testing.T
}

func (c testClosureCleanup) RegisterWithName(_ string, f types.CleanupFunc) {
	c.t.Cleanup(func() { require.NoError(c.t, f()) })
}
func TestClosureRateLimit(t *testing.T) {
	srv := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: srv.Addr()})
	cleaner := testClosureCleanup{t: t}
	ctx := context.Background()
	t.Setenv("WEKBGO_REDIS_NAMESPACE", " one ")
	a := NewClosureLimiter(client, cleaner)
	b := NewClosureLimiter(client, cleaner)
	for i := 0; i < 15; i++ {
		require.True(t, a.Allow(ctx, "ip", 30))
		require.True(t, b.Allow(ctx, "ip", 30))
	}
	require.False(t, b.Allow(ctx, "ip", 30))
	require.True(t, b.Allow(ctx, "other", 30))
	t.Setenv("WEKBGO_REDIS_NAMESPACE", "two")
	c := NewClosureLimiter(client, cleaner)
	require.True(t, c.Allow(ctx, "ip", 30))
	require.NoError(t, client.Close())
	for i := 0; i < 30; i++ {
		require.True(t, c.Allow(ctx, "ip", 30))
	}
	require.False(t, c.Allow(ctx, "ip", 30))
}
