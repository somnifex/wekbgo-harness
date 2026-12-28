package container

import (
	"context"
	"errors"
	"github.com/somnifex/wekbgo/internal/router"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestStartupCleanupRollback(t *testing.T) {
	err := errors.New("construction failed")
	cleaner := NewResourceCleaner()
	workers := &router.WorkerLifecycle{}
	var order []string
	require.PanicsWithValue(t, err, func() {
		defer rollbackStartup(workers, cleaner)
		for _, name := range []string{"db", "client"} {
			cleaner.RegisterWithName(name, func() error { order = append(order, name); return nil })
		}
		workers.Register(func() { order = append(order, "stop") }, func() { order = append(order, "wait") })
		must(err)
	})
	require.Empty(t, cleaner.Cleanup(context.Background()))
	require.Equal(t, []string{"stop", "wait", "client", "db"}, order)
}
