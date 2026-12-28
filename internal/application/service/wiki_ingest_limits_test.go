package service

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/stretchr/testify/require"
)

func TestWikiSlugLease(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { client.Close() })
	s := &wikiIngestService{redisClient: client}
	ctx := t.Context()
	const ttl = 150 * time.Millisecond
	key := wikiSlugLockPrefix + "kb:station"
	unexpected := func(context.Context) error {
		t.Fatal("unexpected page write")
		return nil
	}
	acquired, err := s.withSlugLease(ctx, "kb", "station", ttl, func(lock context.Context) error {
		owner, err := server.Get(key)
		require.NoError(t, err)
		for range 2 {
			server.FastForward(2 * ttl / 3)
			require.Eventually(t, func() bool { return server.TTL(key) == ttl }, time.Second, 5*time.Millisecond)
		}
		require.Equal(t, owner, client.Get(ctx, key).Val())
		short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		ok, err := s.withSlugLock(short, "kb", "station", unexpected)
		require.NoError(t, err)
		require.False(t, ok)
		ok, err = s.withSlugLock(ctx, "elsewhere", "station", func(context.Context) error { return nil })
		require.NoError(t, err)
		require.True(t, ok)
		require.False(t, server.Exists(wikiSlugLockPrefix+"elsewhere:station"))
		require.NoError(t, client.Set(ctx, key, "next", time.Minute).Err())
		select {
		case <-lock.Done():
		case <-time.After(time.Second):
			t.Fatal("lost lease did not cancel work")
		}
		return nil
	})
	require.True(t, acquired)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, "next", client.Get(ctx, key).Val())
	require.Equal(t, time.Minute, server.TTL(key))
	server.SetError("ERR unavailable")
	acquired, err = s.withSlugLock(ctx, "kb", "other", unexpected)
	require.False(t, acquired)
	require.Error(t, err)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	acquired, err = (&wikiIngestService{}).withSlugLock(canceled, "kb", "station", unexpected)
	require.False(t, acquired)
	require.ErrorIs(t, err, context.Canceled)
}

func TestWikiLimitPagesAfterCitations(t *testing.T) {
	for _, limit := range []int{0, 1, 2, 3, 4} {
		for _, doc := range []string{"first", "second"} {
			a := extractedItem{Name: doc, Slug: "entity/a"}
			b := extractedItem{Name: "b", Slug: "entity/b"}
			added := newSlugFromCitation{Name: "c", Slug: "concept/c"}
			e, c, _ := mergeCitationsIntoItems([]extractedItem{b, a, b}, []extractedItem{a}, nil, []newSlugFromCitation{added, added})
			e, c, extra, capped := wikiLimitPages(e, c, limit)
			want := []string{"entity/a", "entity/b", "concept/c"}
			n := len(want)
			if limit > 0 {
				n = limit - 1 // reserve the summary page
			}
			var selected []string
			for _, item := range append(e, c...) {
				selected = append(selected, item.Slug)
			}
			require.Equal(t, want[:n], append([]string{}, selected...))
			require.Equal(t, want[n:], append([]string{}, extra...))
			require.Equal(t, n < len(want), capped)
			if n > 0 {
				require.Equal(t, doc, e[0].Name)
			}
		}
	}
}

func TestWikiExcessLinksSQLite(t *testing.T) {
	db := recoverySQLite(t)
	require.NoError(t, db.Exec("INSERT INTO wiki_pages(id,knowledge_base_id,slug,title,page_type) VALUES ('p','kb','concept/a','A','concept'),('q','elsewhere','concept/b','B','concept')").Error)
	store := repository.NewTaskPendingOpsRepository(db).(wikiStore)
	code := "\n~~~md\n[[concept/b|B]]\n~~~\n"
	got, err := wikiFilterExcessLinks(t.Context(), store, "kb", []string{"concept/a", "concept/b"}, "[[concept/a|A]] [[concept/b|B]] [[concept/c]]"+code)
	require.NoError(t, err)
	require.Equal(t, "[[concept/a|A]] B [[concept/c]]"+code, got)
}
