package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/application/service/retriever"
	apperrors "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type visibilityEngine struct {
	interfaces.RetrieveEngineService
	interfaces.RetrieveEngineRegistry
	fetch func(context.Context, types.RetrieveParams) ([]*types.IndexWithScore, error)
}

func (e *visibilityEngine) GetRetrieveEngineService(types.RetrieverEngineType) (interfaces.RetrieveEngineService, error) {
	return e, nil
}
func (e *visibilityEngine) EngineType() types.RetrieverEngineType {
	return types.QdrantRetrieverEngineType
}
func (e *visibilityEngine) Support() []types.RetrieverType {
	return []types.RetrieverType{types.VectorRetrieverType}
}
func (e *visibilityEngine) Retrieve(ctx context.Context, p types.RetrieveParams) ([]*types.RetrieveResult, error) {
	hits, err := e.fetch(ctx, p)
	if err != nil {
		return nil, err
	}
	return []*types.RetrieveResult{{Results: hits, RetrieverType: p.RetrieverType, RetrieverEngineType: e.EngineType()}}, nil
}

func visibilityGroup(t *testing.T, fetch func(context.Context, types.RetrieveParams) ([]*types.IndexWithScore, error)) *storeGroup {
	t.Helper()
	e := &visibilityEngine{fetch: fetch}
	engine, err := retriever.NewCompositeRetrieveEngine(e, []types.RetrieverEngineParams{{RetrieverType: types.VectorRetrieverType, RetrieverEngineType: e.EngineType()}})
	require.NoError(t, err)
	return &storeGroup{Engine: engine, KBIDs: []string{"kb"}, TopK: 1, BaseParams: []types.RetrieveParams{{RetrieverType: types.VectorRetrieverType, KnowledgeBaseIDs: []string{"kb"}}}}
}

func visibilityService(t *testing.T) *knowledgeBaseService {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, db.Exec(`CREATE TABLE knowledge_bases(id TEXT, deleted_at datetime);
	CREATE TABLE knowledges(id TEXT,knowledge_base_id TEXT,deleted_at datetime,version_stage boolean,enable_status TEXT,parse_status TEXT);
	CREATE TABLE chunks(id TEXT,knowledge_id TEXT,knowledge_base_id TEXT,deleted_at datetime,is_enabled BOOLEAN);
	INSERT INTO knowledge_bases VALUES('kb',NULL),('other',NULL);
	INSERT INTO knowledges VALUES('doc','kb',NULL,false,'enabled','processing'),('stage','kb',NULL,true,'enabled','completed'),('doc','other',NULL,false,'enabled','completed');
	INSERT INTO chunks VALUES('a','doc','kb',NULL,true),('b','doc','kb',NULL,true),('stale','stage','kb',NULL,true),('a','doc','other',NULL,true);`).Error)
	return &knowledgeBaseService{db: db}
}

func visibleHit(chunk string) *types.IndexWithScore {
	return &types.IndexWithScore{ChunkID: chunk, SourceID: chunk, KnowledgeID: "doc", KnowledgeBaseID: "kb", Score: 1}
}

func TestExternalRefillRechecksAndCombinesPublishedHits(t *testing.T) {
	s := visibilityService(t)
	for _, kind := range []string{"", types.KnowledgeTypeFAQ} {
		var depths []int
		g := visibilityGroup(t, func(ctx context.Context, p types.RetrieveParams) ([]*types.IndexWithScore, error) {
			depths = append(depths, p.TopK)
			if p.KnowledgeType != kind {
				return nil, errors.New("wrong retrieval kind")
			}
			stage := visibleHit("stale")
			stage.KnowledgeID = "stage"
			if p.TopK == 2 {
				return []*types.IndexWithScore{stage, visibleHit("a")}, nil
			}
			foreign := visibleHit("a")
			foreign.KnowledgeBaseID = "other"
			image := visibleHit("b")
			image.SourceType = types.ImageSourceType
			if p.TopK == 4 {
				return []*types.IndexWithScore{stage, foreign, image, image}, nil
			}
			return []*types.IndexWithScore{stage, visibleHit("b"), visibleHit("b")}, nil
		})
		g.TopK = 2
		g.BaseParams[0].KnowledgeType = kind
		out, err := s.retrieveFromStores(context.Background(), []*storeGroup{g}, nil)
		require.NoError(t, err)
		require.Equal(t, []int{2, 4, 8}, depths)
		require.Len(t, out, 1)
		require.Len(t, out[0].Results, 2)
		require.Equal(t, "a", out[0].Results[0].ChunkID)
		require.Equal(t, "kb", out[0].Results[0].KnowledgeBaseID)
		require.Equal(t, "b", out[0].Results[1].ChunkID)
	}
}

func TestExternalRefillBoundAndLookupError(t *testing.T) {
	s := visibilityService(t)
	var depths []int
	g := visibilityGroup(t, func(ctx context.Context, p types.RetrieveParams) ([]*types.IndexWithScore, error) {
		depths = append(depths, p.TopK)
		hits := make([]*types.IndexWithScore, p.TopK)
		for i := range hits {
			hits[i] = visibleHit("expired")
		}
		return hits, nil
	})
	out, err := s.retrieveFromStores(context.Background(), []*storeGroup{g}, nil)
	require.NoError(t, err)
	require.Empty(t, out[0].Results)
	require.Equal(t, []int{1, 2, 4, 8, 16, 32, 64, 128, 256, maxRetrievalPoolSize}, depths)
	g = visibilityGroup(t, func(ctx context.Context, p types.RetrieveParams) ([]*types.IndexWithScore, error) {
		if p.TopK == 1 {
			return []*types.IndexWithScore{visibleHit("expired")}, nil
		}
		if err := s.db.Exec("DROP TABLE chunks").Error; err != nil {
			return nil, err
		}
		return []*types.IndexWithScore{visibleHit("a")}, nil
	})
	out, err = s.retrieveFromStores(context.Background(), []*storeGroup{g}, nil)
	require.Error(t, err)
	require.Empty(t, out)
}

func TestMultiStoreOutcomesAndCancellation(t *testing.T) {
	t.Setenv("MULTI_STORE_RETRIEVE_TIMEOUT_SEC", "1")
	s := visibilityService(t)
	slow := visibilityGroup(t, func(ctx context.Context, _ types.RetrieveParams) ([]*types.IndexWithScore, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	live := visibilityGroup(t, func(context.Context, types.RetrieveParams) ([]*types.IndexWithScore, error) {
		return []*types.IndexWithScore{visibleHit("a")}, nil
	})
	empty := visibilityGroup(t, func(context.Context, types.RetrieveParams) ([]*types.IndexWithScore, error) { return nil, nil })
	offline := visibilityGroup(t, func(context.Context, types.RetrieveParams) ([]*types.IndexWithScore, error) {
		return nil, errors.New("offline")
	})
	ctx := context.Background()
	out, err := s.retrieveFromStores(ctx, []*storeGroup{slow, live}, nil)
	require.NoError(t, err)
	require.Len(t, out, 1)
	require.Len(t, out[0].Results, 1)
	out, err = s.retrieveFromStores(ctx, []*storeGroup{offline, empty}, nil)
	require.NoError(t, err)
	require.Len(t, out, 1)
	require.Empty(t, out[0].Results)
	out, err = s.retrieveFromStores(ctx, []*storeGroup{offline, offline}, nil)
	_, typed := apperrors.IsAppError(err)
	require.True(t, typed)
	require.Empty(t, out)
	parent, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	out, err = s.retrieveFromStores(parent, []*storeGroup{live, slow}, nil)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Empty(t, out)
	parent, stop := context.WithCancel(ctx)
	stop()
	out, err = s.retrieveFromStores(parent, []*storeGroup{live, slow}, nil)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, out)
	_, err = s.iterativeRetrieveWithDeduplication(parent, []*storeGroup{live}, 1, "query", 1)
	require.ErrorIs(t, err, context.Canceled)
}

func (e *visibilityEngine) StoreAvailable(_ context.Context, id string) (bool, error) {
	return id != "forbidden", nil
}

func (e *visibilityEngine) GetOrLoadByStoreID(_ context.Context, id string) (interfaces.RetrieveEngineService, error) {
	if id == "offline" {
		return nil, retriever.ErrVectorStoreUnavailable
	}
	return e, nil
}

func TestResolveGroupsSkipsOnlyUnavailableStores(t *testing.T) {
	e := &visibilityEngine{}
	s := &knowledgeBaseService{retrieveEngine: e, ownership: e}
	kb := func(id string) *types.KnowledgeBase {
		k := &types.KnowledgeBase{ID: id, VectorStoreID: &id, EmbeddingModelID: "model"}
		k.IndexingStrategy.VectorEnabled = true
		return k
	}
	live, offline, forbidden := kb("live"), kb("offline"), kb("forbidden")
	resolve := func(kbs ...*types.KnowledgeBase) ([]*storeGroup, error) {
		return s.resolveStoreGroups(context.Background(), kbs[0], kbs, types.SearchParams{QueryEmbedding: []float32{1, 0}}, 1)
	}
	groups, err := resolve(offline, live)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	require.Equal(t, []string{"live"}, groups[0].KBIDs)
	_, err = resolve(offline)
	require.Error(t, err)
	_, err = resolve(live, forbidden)
	require.Error(t, err)
}
