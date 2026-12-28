package service

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/hibiken/asynq"
	"github.com/somnifex/wekbgo/internal/application/access"
	"github.com/somnifex/wekbgo/internal/application/access/policy"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type indexReadRepo struct {
	interfaces.WikiPageRepository
	err   error
	reads int
}

func (r *indexReadRepo) GetBySlug(context.Context, string, string) (*types.WikiPage, error) {
	return nil, r.err
}
func (r *indexReadRepo) ListByTypeLight(context.Context, string, string, int, int) ([]types.WikiIndexEntry, int64, error) {
	r.reads++
	return []types.WikiIndexEntry{{}}, 1, nil
}
func TestIndexViewWithoutIntroIsReadOnly(t *testing.T) {
	r := &indexReadRepo{err: repository.ErrWikiPageNotFound}
	s := &wikiPageService{repo: r}
	for range 2 {
		view, err := s.GetIndexView(context.Background(), "kb", []string{types.WikiPageTypeEntity}, 1, "")
		require.NoError(t, err)
		require.Empty(t, view.Intro)
		require.Zero(t, view.Version)
		require.Len(t, view.Groups, 1)
		require.Len(t, view.Groups[0].Items, 1)
	}
	require.Equal(t, 2, r.reads)
	r.err = errors.New("unavailable")
	_, err := s.GetIndexView(context.Background(), "kb", nil, 0, "")
	require.ErrorIs(t, err, r.err)
	require.Equal(t, 2, r.reads)
}

func adminRepairContext() context.Context {
	ctx := context.WithValue(context.Background(), types.UserIDContextKey, "u")
	ctx = context.WithValue(ctx, types.SystemAdminContextKey, true)
	return types.WithPrincipalAuthSource(types.WithPrincipal(ctx, types.Principal{Type: types.PrincipalWebUser, ID: "u"}), types.AuthSourceWeb)
}
func TestStorageManagementRequiresExplicitAuthority(t *testing.T) {
	require.Error(t, requireStorageManager(context.Background()))
	require.NoError(t, requireStorageManager(adminRepairContext()))
	for _, tc := range []struct {
		scope   types.APIKeyScope
		allowed bool
	}{
		{types.APIKeyScope{KeyID: 1, ScopeType: types.APIKeyScopePlatform}, false},
		{types.APIKeyScope{KeyID: 1, ScopeType: types.APIKeyScopeApplication, Capabilities: types.StringArray{string(types.APIKeyCapabilityManageStorageBackends)}}, false},
		{types.APIKeyScope{KeyID: 1, ScopeType: types.APIKeyScopePlatform, Capabilities: types.StringArray{string(types.APIKeyCapabilityManageStorageBackends)}}, true},
	} {
		require.Equal(t, tc.allowed, requireStorageManager(types.WithAPIKeyScope(adminRepairContext(), tc.scope)) == nil)
	}
}

type wikiRepairQueue struct{ calls int }

func (q *wikiRepairQueue) Enqueue(*asynq.Task, ...asynq.Option) (*asynq.TaskInfo, error) {
	q.calls++
	if q.calls > 1 {
		return nil, asynq.ErrTaskIDConflict
	}
	return &asynq.TaskInfo{}, nil
}
func TestDocumentProgressPostgresScope(t *testing.T) {
	dsn := os.Getenv("WEKBGO_REPAIR_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires a temporary PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	for _, stmt := range []string{
		"CREATE TEMP TABLE kb_permissions(kb_id text,revision int,visibility text,published boolean)",
		"CREATE TEMP TABLE knowledge_bases(id text,name text,deleted_at timestamptz,indexing_strategy jsonb,wiki_config jsonb)",
		"CREATE TEMP TABLE knowledges(id text,knowledge_base_id text,type text,parse_status text,title text,file_name text,created_at timestamptz,updated_at timestamptz,deleted_at timestamptz)",
		"CREATE TEMP TABLE task_pending_ops(id bigint,task_type text,scope text,scope_id text,dedup_key text,op text,payload jsonb,claimed_at timestamptz,fail_count int)",
		"CREATE TEMP TABLE task_dead_letters(id bigint,task_type text,scope text,scope_id text,related_id text,failed_at timestamptz,payload jsonb,last_error text,fail_count int)",
		"CREATE TEMP TABLE knowledge_processing_spans(id bigint,knowledge_id text,attempt int,kind text,name text,status text,error_code text,started_at timestamptz,finished_at timestamptz,updated_at timestamptz)",
		`INSERT INTO kb_permissions VALUES ('a',1,'restricted',true),('b',1,'restricted',true)`,
		`INSERT INTO knowledge_bases SELECT kb_id,kb_id,NULL,'{"wiki_enabled":true}',NULL FROM kb_permissions`,
	} {
		require.NoError(t, db.Exec(stmt).Error)
	}
	q := &wikiRepairQueue{}
	svc := NewDocumentProgressService(db, q)
	ctx := access.WithPolicy(adminRepairContext(), access.PermissionStore{DB: db}, policy.TaskView)
	filter := DocumentProgressFilter{KnowledgeBaseID: "a", Page: 1, PageSize: 1, Status: "unfinished"}
	page, err := svc.List(ctx, filter)
	require.NoError(t, err)
	require.Zero(t, page.Total)
	require.NoError(t, db.Exec(`INSERT INTO knowledges VALUES ('visible','a','manual','completed','title',NULL,now(),now(),NULL),('hidden','b','manual','failed','secret',NULL,now(),now(),NULL),('removed','a','manual','failed','removed',NULL,now(),now(),now())`).Error)
	require.NoError(t, db.Exec(`INSERT INTO knowledge_processing_spans(id,knowledge_id,attempt,kind,name,status) VALUES (1,'visible',1,'stage','postprocess.wiki','done'),(2,'visible',2,'stage','postprocess.wiki','running')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO task_pending_ops VALUES(1,'wiki:ingest','knowledge_base','a','visible','ingest','{"op":"ingest","knowledge_id":"visible","attempt":2}',NULL,0)`).Error)
	for status, want := range map[string]int64{"unfinished": 1, "all": 1, "completed": 0, "failed": 0} {
		filter.Status = status
		page, err = svc.List(ctx, filter)
		require.NoError(t, err)
		require.Equal(t, want, page.Total, status)
	}
	filter.Search = "secret"
	page, err = svc.List(ctx, filter)
	require.NoError(t, err)
	require.Zero(t, page.Total)
	_, err = svc.Detail(ctx, "hidden")
	require.NoError(t, err, "system administrators can view all task details")
	_, err = svc.Detail(ctx, "removed")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	detail, err := svc.Detail(ctx, "visible")
	require.NoError(t, err)
	require.True(t, detail.Document.CanStart)
	require.EqualValues(t, 2, detail.Document.Attempt)
	for i := 0; i < 2; i++ {
		res, err := svc.StartWiki(ctx, DocumentWikiStartRequest{Count: 1})
		require.NoError(t, err)
		require.Equal(t, 1-i, res.Started)
		require.Equal(t, i, res.AlreadyQueued)
	}
	regular := context.WithValue(ctx, types.SystemAdminContextKey, false)
	_, err = svc.Detail(regular, "visible")
	require.ErrorIs(t, err, access.ErrForbidden)
	_, err = svc.StartWiki(regular, DocumentWikiStartRequest{KnowledgeID: "visible", Count: 1})
	require.ErrorIs(t, err, access.ErrForbidden)
	require.Equal(t, 2, q.calls)
}

func TestStandaloneAtomicWritesPostgres(t *testing.T) {
	dsn := os.Getenv("WEKBGO_REPAIR_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires a temporary PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	schema, err := os.ReadFile("../../database/schema.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec("CREATE TEMP SEQUENCE chunks_seq_id_seq").Error)
	for _, name := range []string{"mcp_endpoints", "chunks"} {
		_, tail, ok := strings.Cut(string(schema), "CREATE TABLE "+name+" (")
		require.True(t, ok)
		columns, _, ok := strings.Cut(tail, ");")
		require.True(t, ok)
		require.NoError(t, db.Exec("CREATE TEMP TABLE "+name+" ("+strings.ReplaceAll(columns, "DEFAULT uuid_generate_v4()", "")+", PRIMARY KEY(id))").Error)
	}
	require.NoError(t, db.Exec("CREATE TEMP TABLE mcp_endpoint_roles(endpoint_id text, user_role_id text, created_at timestamptz)").Error)
	ctx := context.Background()
	t.Run("endpoint writes check current version and preserve last use", func(t *testing.T) {
		r := repository.NewMCPEndpointRepository(db)
		ep := &types.MCPEndpoint{ID: "endpoint", Enabled: false, Name: "first"}
		require.NoError(t, r.Create(ctx, ep))
		ep, err := r.GetByID(ctx, ep.ID)
		require.NoError(t, err)
		require.False(t, ep.Enabled)
		stale := *ep
		require.NoError(t, r.TouchLastUsed(ctx, ep.ID))
		ep.Enabled = true
		ep.Name = "second"
		require.NoError(t, r.Update(ctx, ep))
		require.Error(t, r.Update(ctx, &stale))
		require.Error(t, r.Delete(ctx, &stale))
		ep, err = r.GetByID(ctx, ep.ID)
		require.NoError(t, err)
		require.True(t, ep.Enabled)
		require.NotNil(t, ep.LastUsedAt)
		require.NoError(t, r.Delete(ctx, ep))
		require.Error(t, r.Update(ctx, ep))
		gone, err := r.GetByID(ctx, ep.ID)
		require.NoError(t, err)
		require.Nil(t, gone)
	})
	t.Run("FAQ replacement rollback and replay", func(t *testing.T) {
		for _, stmt := range []string{
			"CREATE TEMP TABLE knowledges(id text primary key,knowledge_base_id text,type text,storage_size bigint,updated_at timestamptz,processed_at timestamptz,deleted_at timestamptz,parse_status text default 'completed')",
			"CREATE TEMP TABLE storage_usage(object_bytes bigint,index_bytes bigint)",
			"INSERT INTO storage_usage VALUES(0,10)",
			"CREATE TEMP TABLE system_settings(key text primary key,value jsonb)",
			"CREATE TEMP TABLE task_scopes(id text primary key,source_id text, kind text,faq_cleanup jsonb)",
			"INSERT INTO knowledges VALUES('doc','kb','faq',10,now(),NULL,NULL)",
		} {
			require.NoError(t, db.Exec(stmt).Error)
		}
		require.NoError(t, db.Exec("INSERT INTO task_scopes VALUES('op','kb',?,NULL)", types.TypeFAQImport).Error)
		var doc types.Knowledge
		require.NoError(t, db.First(&doc).Error)
		svc := &knowledgeService{db: db}
		makeRows := func(id string) []*types.Chunk {
			return []*types.Chunk{{ID: id, KnowledgeID: "doc", KnowledgeBaseID: "kb", ChunkType: types.ChunkTypeFAQ, Content: id}}
		}
		old := makeRows("original")
		require.NoError(t, repository.NewChunkRepository(db).CreateChunks(ctx, old))
		ok := func(*gorm.DB) error { return nil }
		revoked := func(*gorm.DB) error { return access.ErrForbidden }
		require.ErrorIs(t, svc.swapFAQChunks(ctx, &doc, makeRows("denied"), old, "op", 1, revoked), access.ErrForbidden)
		require.Error(t, svc.swapFAQChunks(ctx, &doc, makeRows("original"), old, "op", 1, ok))
		var count int64
		require.NoError(t, db.Model(&types.Chunk{}).Where("id=?", "original").Count(&count).Error)
		require.EqualValues(t, 1, count)
		stale := doc
		require.NoError(t, svc.swapFAQChunks(ctx, &doc, makeRows("new"), old, "op", 5, ok))
		require.Error(t, svc.swapFAQChunks(ctx, &doc, makeRows("replay"), nil, "op", 5, ok))
		require.Error(t, svc.swapFAQChunks(ctx, &stale, makeRows("conflict"), nil, "", 5, ok))
		require.NoError(t, svc.swapFAQChunks(ctx, &doc, makeRows("extra"), nil, "", 2, ok))
		var ids []string
		require.NoError(t, db.Model(&types.Chunk{}).Order("id").Pluck("id", &ids).Error)
		require.Equal(t, []string{"extra", "new"}, ids)
		var cleanup string
		require.NoError(t, db.Raw("SELECT faq_cleanup::text FROM task_scopes").Scan(&cleanup).Error)
		require.JSONEq(t, "[\"original\"]", cleanup)
		require.NoError(t, db.First(&doc).Error)
		require.EqualValues(t, 17, doc.StorageSize)
	})
}
