package governance

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/database"
	"github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func testLedger(t *testing.T) *Service {
	t.Helper()
	db, closeDB, err := database.OpenSQLite(filepath.Join(t.TempDir(), "ledger.db"), false, true, &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = closeDB() })
	return New(db)
}
func TestModelBudgetConcurrency(t *testing.T) {
	s := testLedger(t)
	ctx := context.Background()
	p, err := s.Policy(ctx)
	require.NoError(t, err)
	p.DailyCalls = 1
	p.Fallbacks = map[string][]string{"a": {"a", "b", "b", "c"}}
	saved, err := s.Update(ctx, p)
	require.NoError(t, err)
	require.Equal(t, []string{"b", "c"}, saved.Fallbacks["a"])
	_, err = s.Update(ctx, p)
	require.ErrorIs(t, err, ErrRevision)
	results := make(chan error, 2)
	for _, id := range []string{"one", "two"} {
		go func() { results <- s.Reserve(ctx, api.Reservation{ID: id, ModelID: "a", Input: 12}) }()
	}
	a, b := <-results, <-results
	require.True(t, a == nil && errors.Is(b, api.ErrBudget) || b == nil && errors.Is(a, api.ErrBudget), "first=%v second=%v", a, b)
	report, err := s.Report(ctx, "", "", 100)
	require.NoError(t, err)
	require.Len(t, report.Recent, 1)
	require.EqualValues(t, 1, report.Totals[0].Calls)
	require.NoError(t, s.Settle(ctx, report.Recent[0].ID, api.Settlement{Status: api.Cancelled}))
	require.NoError(t, s.Reserve(ctx, api.Reservation{ID: "later", ModelID: "a"}))
}
func TestModelBudgetAccounting(t *testing.T) {
	s := testLedger(t)
	ctx := api.WithScope(types.WithAuditAPIKey(context.Background(), types.AuditAPIKey{ID: 123}), api.ModelScope{Source: "summary", KB: "kb", Document: "doc"})
	now := time.Date(2026, 3, 1, 0, 1, 0, 0, time.FixedZone("test", 3600))
	s.now = func() time.Time { return now }
	p, err := s.Policy(ctx)
	require.NoError(t, err)
	p.DailyCost["USD"] = 0.000020
	_, err = s.Update(ctx, p)
	require.NoError(t, err)
	r := api.Reservation{ID: "a", ModelID: "m", Input: 10, Output: 5}
	require.ErrorIs(t, s.Reserve(ctx, r), api.ErrBudget)
	r.Price = &api.Price{Input: 1, Output: 2}
	require.NoError(t, s.Reserve(ctx, r))
	r.ID = "b"
	require.ErrorIs(t, s.Reserve(ctx, r), api.ErrBudget)
	r.Price.Currency = "CNY"
	require.NoError(t, s.Reserve(ctx, r))
	require.NoError(t, s.Settle(ctx, "a", api.Settlement{Status: api.Unknown}))
	report, err := s.Report(ctx, "2026-02-28", "2026-02-28", 100)
	require.NoError(t, err)
	require.Len(t, report.Totals, 2)
	require.EqualValues(t, 1, report.Totals[1].UnknownCalls)
	require.EqualValues(t, 15, report.Totals[1].ReservedTokens)
	now = now.Add(2 * time.Hour)
	for range 2 {
		require.NoError(t, s.Settle(ctx, "a", api.Settlement{Status: api.Settled, Usage: types.TokenUsage{PromptTokens: 6, CompletionTokens: 1}}))
	}
	report, err = s.Report(ctx, "2026-02-28", "2026-02-28", 100)
	require.NoError(t, err)
	require.Len(t, report.Totals, 2)
	require.Equal(t, 0.000008, report.Totals[1].Cost)
	require.EqualValues(t, 7, report.Totals[1].Tokens)
	require.Zero(t, report.Totals[1].ReservedTokens)
	require.Zero(t, report.Totals[1].UnknownCalls)
	require.Equal(t, "doc", report.Recent[0].KnowledgeID)
	require.EqualValues(t, 123, report.Recent[0].KeyID)
	_, err = s.Report(ctx, "2025-12-01", "2026-03-31", 100)
	require.ErrorIs(t, err, ErrInvalid)
}
func TestModelCircuit(t *testing.T) {
	s := testLedger(t)
	ctx := context.Background()
	p, err := s.Policy(ctx)
	require.NoError(t, err)
	p.FailureThreshold = 1
	p, err = s.Update(ctx, p)
	require.NoError(t, err)
	now := time.Now()
	s.now = func() time.Time { return now }
	permit, err := s.Allow(ctx, p, "a", "first")
	require.NoError(t, err)
	require.NotNil(t, permit)
	require.NoError(t, permit.Complete(ctx, true))
	permit, err = s.Allow(ctx, p, "a", "first")
	require.NoError(t, err)
	require.Nil(t, permit)
	permit, err = s.Allow(ctx, p, "a", "second")
	require.NoError(t, err)
	require.NotNil(t, permit)
	now = now.Add(61 * time.Second)
	probe, err := s.Allow(ctx, p, "a", "first")
	require.NoError(t, err)
	require.NotNil(t, probe)
	other, err := s.Allow(ctx, p, "a", "first")
	require.NoError(t, err)
	require.Nil(t, other)
	require.NoError(t, probe.Complete(ctx, false))
	other, err = s.Allow(ctx, p, "a", "first")
	require.NoError(t, err)
	require.NotNil(t, other)
}
