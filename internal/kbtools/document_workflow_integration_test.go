package kbtools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/application/service"
	"github.com/somnifex/wekbgo/internal/config"
	"github.com/somnifex/wekbgo/internal/infrastructure/chunker"
	"github.com/somnifex/wekbgo/internal/kbtools"
	"github.com/somnifex/wekbgo/internal/models/chat"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type summaryKB struct {
	interfaces.KnowledgeBaseService
}

func (summaryKB) GetKnowledgeBaseByID(_ context.Context, id string) (*types.KnowledgeBase, error) {
	return &types.KnowledgeBase{ID: id, SummaryModelID: "capture"}, nil
}

type summaryModel struct {
	interfaces.ModelService
	chatAPI
	input string
}

func (m *summaryModel) GetChatModel(context.Context, string) (chat.Chat, error) {
	return m, nil
}

type chatAPI = chat.Chat

func (m *summaryModel) Chat(_ context.Context, messages []chat.Message, _ *chat.ChatOptions) (*types.ChatResponse, error) {
	m.input = messages[len(messages)-1].Content
	return &types.ChatResponse{Content: "测试摘要"}, nil
}

type documentFixture struct {
	db     *gorm.DB
	docs   interfaces.KnowledgeService
	chunks interfaces.ChunkService
	model  *summaryModel
}

func TestSummaryInputSQLite(t *testing.T) {
	const image = "![图](a.png)"
	const caption = "示意图 ![附图](b.png)"
	for _, tc := range []struct {
		name                 string
		lines, size, overlap int
	}{
		{"continuous", 80, 100, 0},
		{"overlap", 80, 100, 10},
		{"image", 36, 100, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDocumentFixture(t)
			ctx := t.Context()
			doc := &types.Knowledge{ID: "doc", KnowledgeBaseID: "kb", ParseStatus: types.ParseStatusCompleted}
			require.NoError(t, f.db.Create(doc).Error)
			body := image + "\n" + strings.Repeat("周期中文\n", tc.lines) + image
			parts := chunker.Split(body, chunker.SplitterConfig{Strategy: chunker.StrategyLegacy, ChunkSize: tc.size, ChunkOverlap: tc.overlap})
			require.GreaterOrEqual(t, len(parts), 3)
			require.Equal(t, tc.overlap, parts[0].End-parts[1].Start)
			var rows []*types.Chunk
			for i, p := range parts {
				rows = append(rows, &types.Chunk{ID: fmt.Sprintf("part-%02d", i), ChunkType: types.ChunkTypeText, Content: p.Content, ChunkIndex: i, StartAt: p.Start, EndAt: p.End})
			}
			// Write conflicting evidence first to exercise the stable parent order.
			rows = append(rows,
				&types.Chunk{ID: "conflict", ParentChunkID: "part-02", ChunkType: types.ChunkTypeImageCaption, ImageInfo: `[{"url":"a.png","caption":"旧说明","ocr_text":"旧识别"}]`},
				&types.Chunk{ID: "broken", ParentChunkID: "part-01", ChunkType: types.ChunkTypeImageOCR, ImageInfo: "{"},
				&types.Chunk{ID: "caption", ParentChunkID: "part-01", ChunkType: types.ChunkTypeImageCaption, ImageInfo: `[{"url":"a.png","caption":"` + caption + `"},{"url":"b.png","caption":"附图说明"},{"caption":"无地址"}]`},
				&types.Chunk{ID: "ocr", ParentChunkID: "part-00", ChunkType: types.ChunkTypeImageOCR, ImageInfo: `[{"url":"a.png","ocr_text":"识别内容"}]`},
			)
			for _, row := range rows {
				row.KnowledgeID, row.KnowledgeBaseID, row.IsEnabled = doc.ID, doc.KnowledgeBaseID, true
			}
			require.NoError(t, f.chunks.GetRepository().CreateChunks(ctx, rows))
			block := image + "\n<image_caption>" + caption + "</image_caption>"
			if tc.name == "image" {
				block += "\n<image_ocr>识别内容</image_ocr>"
			}
			want := strings.ReplaceAll(body, image, block) + "\n<image_caption>附图说明</image_caption>"
			for range 3 {
				f.model.input = ""
				_, err := f.docs.RegenerateKnowledgeSummary(ctx, doc.ID)
				require.NoError(t, err)
				require.Equal(t, want, f.model.input)
			}
			stored, err := f.docs.GetKnowledgeByIDOnly(ctx, doc.ID)
			require.NoError(t, err)
			require.Equal(t, "测试摘要", stored.Description)
		})
	}
}

func newDocumentFixture(t *testing.T) documentFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(&types.Knowledge{}, &types.Chunk{}, &types.KnowledgeProcessingSpan{},
		&types.KnowledgeTag{}, &types.KnowledgeTagRelation{}))
	docs := repository.NewKnowledgeRepository(db)
	chunks := repository.NewChunkRepository(db)
	model := &summaryModel{}
	chunkSvc := service.NewChunkService(chunks, docs, nil, model, nil, nil, nil, nil)
	cfg := &config.Config{Conversation: &config.ConversationConfig{}}
	docSvc, err := service.NewKnowledgeService(db, nil, cfg, docs, nil, summaryKB{}, chunkSvc, chunks,
		nil, nil, nil, nil, nil, model, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	return documentFixture{db, docSvc, chunkSvc, model}
}

func TestDocumentToolsSQLite(t *testing.T) {
	f := newDocumentFixture(t)
	ctx := t.Context()
	require.NoError(t, f.db.Create(&types.KnowledgeTag{ID: "visible", KnowledgeBaseID: "kb", Name: "已选"}).Error)
	for _, d := range []*types.Knowledge{
		{ID: "faq", Title: "Alpha FAQ", Type: types.KnowledgeTypeFAQ},
		{ID: "text", FileName: "ALPHA.txt"},
		{ID: "unselected", Title: "alpha"},
		{ID: "staged", Title: "alpha", VersionStage: true},
		{ID: "other", Title: "Beta"},
	} {
		d.KnowledgeBaseID, d.ParseStatus = "kb", types.ParseStatusCompleted
		require.NoError(t, f.db.Create(d).Error)
		if d.ID != "unselected" {
			require.NoError(t, f.db.Create(&types.KnowledgeTagRelation{KnowledgeID: d.ID, TagID: "visible"}).Error)
		}
	}
	targets := types.SearchTargets{{Type: types.SearchTargetTypeKnowledgeBase, KnowledgeBaseID: "kb", TagIDs: []string{"visible"}}}
	list := kbtools.NewListDocumentsTool(f.docs, targets)
	page := func(n int) *types.ToolResult {
		t.Helper()
		args, err := json.Marshal(kbtools.ListDocumentsInput{KnowledgeBaseID: "kb", Keyword: "alpha", Page: n, PageSize: 2})
		require.NoError(t, err)
		res, err := list.Execute(ctx, args)
		require.NoError(t, err)
		require.True(t, res.Success)
		require.Equal(t, int64(2), res.Data["total_docs"])
		require.NotContains(t, res.Data, "next_page")
		return res
	}
	first := page(1)
	require.Len(t, first.Data["documents"], 2)
	require.Contains(t, first.Output, `knowledge_id="faq"`)
	require.Contains(t, first.Output, `knowledge_id="text"`)
	last := page(2)
	require.Empty(t, last.Data["documents"])
	require.Contains(t, last.Output, "Last page is 1.")

	faq := &types.Chunk{ID: "entry", KnowledgeID: "faq", KnowledgeBaseID: "kb", ChunkType: types.ChunkTypeFAQ, Content: "如何申请", IsEnabled: true}
	require.NoError(t, faq.SetFAQMetadata(&types.FAQChunkMetadata{
		StandardQuestion: faq.Content, NegativeQuestions: []string{"撤销申请"}, Answers: []string{"登录后台", "提交表格"},
	}))
	disabled := *faq
	disabled.ID, disabled.IsEnabled = "disabled", false
	text := *faq
	text.ID, text.KnowledgeID, text.ChunkType = "paragraph", "text", types.ChunkTypeText
	require.NoError(t, f.chunks.GetRepository().CreateChunks(ctx, []*types.Chunk{faq, &disabled, &text}))
	read := kbtools.NewReadDocumentTool(f.docs, f.chunks, targets)
	for _, tc := range []struct {
		id, query string
		regex     bool
		count     int
	}{
		{"faq", "表格 申请 后台", false, 1},
		{"entry", "^提交表格$", true, 1},
		{"faq", "(?s)后台.*提交", true, 0},
		{"faq", "撤销申请", false, 0},
		{"text", "后台", false, 0},
		{"text", "申请 如何", false, 1},
	} {
		args, err := json.Marshal(kbtools.ReadDocumentInput{ID: tc.id, Query: tc.query, Regex: tc.regex})
		require.NoError(t, err)
		res, err := read.Execute(ctx, args)
		require.NoError(t, err)
		require.True(t, res.Success)
		require.Equal(t, tc.count, res.Data["match_count"], tc.query)
		require.Equal(t, int64(1), res.Data["total_chunks"])
		if tc.count > 0 && tc.id != "text" {
			require.Equal(t, []string{"entry"}, res.Data["chunk_ids"])
			require.Contains(t, res.Output, "登录后台")
			require.Contains(t, res.Output, "提交表格")
			require.NotContains(t, res.Output, "撤销申请")
		}
	}
}
