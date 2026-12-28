package service

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/somnifex/wekbgo/internal/application/access"
	"github.com/somnifex/wekbgo/internal/application/repository"
	werrors "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/infrastructure/chunker"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
)

func TestStoredProcessOptions(t *testing.T) {
	var o types.KnowledgeProcessOverrides
	require.NoError(t, json.Unmarshal([]byte(`{"chunking_config":{"chunk_overlap":0,"enable_parent_child":false,"separators":[]},"extract_config":{"enabled":false},"parser_engine_overrides":{"xlsx_first_row_as_header":"false"}}`), &o))
	k := &types.Knowledge{Metadata: types.JSON(`{"external_id":"source"}`)}
	require.NoError(t, k.SetProcessOverrides(&o))
	original := string(k.Metadata)
	require.Contains(t, original, "_explicit")
	public := string(k.PublicMetadata())
	require.NotContains(t, public, "_explicit")
	require.Contains(t, public, "external_id")
	require.Contains(t, public, `"separators":[]`)
	require.Equal(t, original, string(k.Metadata))
	kb := &types.KnowledgeBase{ChunkingConfig: types.ChunkingConfig{ChunkSize: 550, ChunkOverlap: 60, EnableParentChild: true, Separators: []string{"-"}}, ExtractConfig: &types.ExtractConfig{Enabled: true}}
	eff, err := resolveStoredProcessConfig(kb, k)
	require.NoError(t, err)
	require.Equal(t, 550, eff.ChunkingConfig.ChunkSize)
	require.Zero(t, eff.ChunkingConfig.ChunkOverlap)
	require.False(t, eff.ChunkingConfig.EnableParentChild)
	require.Empty(t, eff.ChunkingConfig.Separators)
	require.False(t, eff.ExtractConfig.Enabled)
	kb.ChunkingConfig.ChunkSize = 750
	kb.ChunkingConfig.ChunkOverlap = 150
	eff, err = resolveStoredProcessConfig(kb, k)
	require.NoError(t, err)
	require.Equal(t, 750, eff.ChunkingConfig.ChunkSize)
	require.Zero(t, eff.ChunkingConfig.ChunkOverlap)
	require.Equal(t, original, string(k.Metadata))
	require.NoError(t, k.SetProcessOverrides(&types.KnowledgeProcessOverrides{}))
	require.JSONEq(t, `{"external_id":"source"}`, string(k.Metadata))
	k.Metadata = types.JSON(`{"external_id":"source","process_overrides":{"parser_engine_overrides":{"mineru_endpoint":"private"},"vlm_config":{"api_key":"private"}}}`)
	require.NotContains(t, string(k.PublicMetadata()), "private")
	_, err = resolveStoredProcessConfig(kb, k)
	require.Error(t, err)
	k.Metadata = types.JSON(original)
	for _, size := range []int{-1, 0, 99, 100, 10000, 10001} {
		o.ChunkingConfig.ChunkSize = &size
		preflight := ValidateProcessOverrides(t.Context(), kb, &o, nil)
		_, apply := ApplyKnowledgeProcessOverrides(t.Context(), kb, k, &o, nil, nil)
		for _, err := range []error{preflight, apply} {
			if size == 0 || size == 100 || size == 10000 {
				require.NoError(t, err)
				continue
			}
			var badRequest *werrors.AppError
			require.ErrorAs(t, err, &badRequest)
			require.Equal(t, http.StatusBadRequest, badRequest.HTTPCode)
			require.Equal(t, original, string(k.Metadata))
		}
		k.Metadata = types.JSON(original)
	}
}

func TestStoredChunkLimits(t *testing.T) {
	kb := &types.KnowledgeBase{ChunkingConfig: types.ChunkingConfig{ChunkOverlap: 60, EnableParentChild: true, ParentChunkSize: 2048, ChildChunkSize: 300, TokenLimit: 128}}
	for size, want := range map[int]int{0: chunker.DefaultChunkSize, 1: 100, 10001: 10000} {
		doc := &types.Knowledge{FileType: "txt"}
		require.NoError(t, doc.SetProcessOverrides(&types.KnowledgeProcessOverrides{ChunkingConfig: &types.ChunkingConfigOverride{ChunkSize: &size, ChunkOverlap: new(0)}}))
		original := string(doc.Metadata)
		options, err := doc.ProcessOverrides()
		require.NoError(t, err)
		eff, err := resolveFileImportProcessConfig(t.Context(), kb, "txt", options, nil)
		require.NoError(t, err)
		base := buildSplitterConfigFromChunking(eff.ChunkingConfig)
		require.Equal(t, want, base.ChunkSize)
		require.Zero(t, base.ChunkOverlap)
		parent, child := buildParentChildConfigs(eff.ChunkingConfig, base)
		require.Equal(t, 2048, parent.ChunkSize)
		require.Zero(t, parent.ChunkOverlap)
		require.Equal(t, 300, child.ChunkSize)
		require.Equal(t, 128, child.TokenLimit)
		require.Equal(t, original, string(doc.Metadata))
		require.Equal(t, size, *options.ChunkingConfig.ChunkSize)
	}
}

func TestParserRulePriority(t *testing.T) {
	system := map[string]string{"mineru_endpoint": "server"}
	cc := types.ChunkingConfig{ParserEngineRules: []types.ParserEngineRule{{FileTypes: []string{"xlsx"}, Engine: "builtin", XLSXFirstRowAsHeader: new(true)}}}
	got, err := MergeParserEngineOverrides(system, map[string]string{"xlsx_first_row_as_header": "false"}, cc, "xlsx")
	require.NoError(t, err)
	require.Equal(t, "false", got["xlsx_first_row_as_header"])
	require.Len(t, system, 1)
	got, err = MergeParserEngineOverrides(nil, nil, types.ChunkingConfig{}, "txt")
	require.NoError(t, err)
	got["custom"] = "writable"
	for _, key := range []string{"unknown", "mineru_endpoint", "api_key"} {
		_, err = MergeParserEngineOverrides(system, map[string]string{key: "value"}, cc, "xlsx")
		require.Error(t, err)
	}
	require.Equal(t, map[string]string{"mineru_endpoint": "server"}, system)
}

func TestStoredParserOptionsSQLite(t *testing.T) {
	db := recoverySQLite(t)
	kb := &types.KnowledgeBase{ID: "kb"}
	require.NoError(t, db.First(kb).Error)
	ctx, err := access.WithKBTaskWrite(t.Context(), kb)
	require.NoError(t, err)
	s := knowledgeService{db: db, repo: repository.NewKnowledgeRepository(db), kbService: updateKBStub{kb: kb}}
	meta := types.JSON(`{"process_overrides":{"parser_engine_overrides":{"retired":"1"}}}`)
	require.NoError(t, db.Model(&types.Knowledge{}).Where("id=?", "doc").Updates(map[string]any{
		"metadata": meta, "file_path": "new.txt", "file_type": "txt", "parse_status": types.ParseStatusPending,
		"updated_at": time.Now().UTC().Truncate(time.Microsecond),
	}).Error)
	read := func() *types.Knowledge {
		t.Helper()
		doc, err := s.repo.GetKnowledgeByID(ctx, "doc")
		require.NoError(t, err)
		return doc
	}
	before := read()
	_, err = s.ReparseKnowledge(ctx, "doc", &types.KnowledgeProcessOverrides{ChunkingConfig: &types.ChunkingConfigOverride{ChunkSize: new(99)}})
	var invalid *werrors.AppError
	require.ErrorAs(t, err, &invalid)
	require.Equal(t, http.StatusBadRequest, invalid.HTTPCode)
	require.Equal(t, before, read())
	stale, next := *before, *before
	stale.UpdatedAt = before.UpdatedAt.Add(-time.Second)
	next.Metadata = types.JSON("{}")
	_, err = s.beginReparse(ctx, kb, &stale, &next)
	var conflict *werrors.AppError
	require.ErrorAs(t, err, &conflict)
	require.Equal(t, http.StatusConflict, conflict.HTTPCode)
	require.Equal(t, before, read())
	var spans int64
	require.NoError(t, db.Model(&types.KnowledgeProcessingSpan{}).Count(&spans).Error)
	require.Zero(t, spans)
	run := func(path string) {
		t.Helper()
		data, err := json.Marshal(types.DocumentProcessPayload{KnowledgeID: "doc", KnowledgeBaseID: "kb", FileType: "txt", FilePath: path})
		require.NoError(t, err)
		require.NoError(t, s.ProcessDocument(t.Context(), asynq.NewTask(types.TypeDocumentProcess, data)))
	}
	run("old.txt")
	require.Equal(t, before, read())
	run("new.txt")
	after := read()
	require.Equal(t, types.ParseStatusFailed, after.ParseStatus)
	require.Contains(t, after.ErrorMessage, "文档解析选项无效")
	require.Equal(t, before.Metadata, after.Metadata)
	require.Equal(t, before.FilePath, after.FilePath)
	var old types.Chunk
	require.NoError(t, db.Where("id=?", "old").Take(&old).Error)
	require.True(t, old.IsEnabled)
	require.Equal(t, "潮汐", old.Content)
}
