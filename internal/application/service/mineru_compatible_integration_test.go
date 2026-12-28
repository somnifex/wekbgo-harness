package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/somnifex/wekbgo/internal/infrastructure/chunker"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/somnifex/wekbgo/internal/utils"
)

type mcMemoryStorage struct {
	interfaces.FileService
	saved int
}

func (m *mcMemoryStorage) SaveBytes(_ context.Context, data []byte, name string, _ bool) (string, error) {
	if len(data) > 0 {
		m.saved++
	}
	return "local://test/" + name, nil
}
func TestCompatibleIngest(t *testing.T) {
	dir := os.Getenv("MC_RESULTS")
	if dir == "" {
		t.Skip("需先运行项目回放")
	}
	paths, e := filepath.Glob(filepath.Join(dir, "*.json"))
	if e != nil || len(paths) != 11 {
		t.Fatal(len(paths), e)
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			raw, e := os.ReadFile(path)
			if e != nil {
				t.Fatal(e)
			}
			var x struct {
				Result   *types.ReadResult
				Skip     []bool
				Captions []string
			}
			if e = json.Unmarshal(raw, &x); e != nil || x.Result == nil {
				t.Fatal(e)
			}
			r := x.Result
			for i := range r.ImageRefs {
				r.ImageRefs[i].SkipMultimodal = x.Skip[i]
				r.ImageRefs[i].ParserCaption = x.Captions[i]
			}
			parsed := r.MarkdownContent
			sanitizeReadResult(r)
			r.MarkdownContent = docparser.NormalizeHTMLTables(chunker.NormalizeLineEndings(r.MarkdownContent))
			m := new(mcMemoryStorage)
			final, stored, e := docparser.NewImageResolver().ResolveAndStore(context.Background(), r, m)
			if e != nil || len(stored) != len(x.Skip) || m.saved != len(stored) {
				t.Fatalf("stored=%d saves=%d refs=%d err=%v", len(stored), m.saved, len(x.Skip), e)
			}
			for i, s := range stored {
				if len(s.SourceLocators) != 1 || s.SourceLocators[0].Page != r.ImageRefs[i].SourceLocators[0].Page || s.SkipMultimodal != x.Skip[i] || !strings.Contains(final, s.ServingURL) {
					t.Fatal("图片定位或分发异常", i)
				}
			}
			kb := &types.KnowledgeBase{}
			kb.ImageProcessingConfig.ImageVectorEnabled = true
			tasks := imagePayloads(&types.Knowledge{}, kb, stored, []types.ParsedChunk{{Content: final, ChunkID: "owner"}}, r.Metadata, "zh", 1, "")
			for i, p := range tasks {
				if p.ParserCaption != x.Captions[i] || p.ChunkID != "owner" {
					t.Fatal("图注或归属不一致")
				}
			}
			if filepath.Base(path) == "flow.json" && tasks[0].ParserCaption == "" {
				t.Fatal("流程图内容丢失")
			}
			idx := buildSourceIndex(parsed, r.SourceBlocks, final, stored)
			flat := chunker.Split(final, chunker.SplitterConfig{ChunkSize: 512, ChunkOverlap: 32})
			pc := chunker.SplitParentChild(final, chunker.SplitterConfig{ChunkSize: 1024}, chunker.SplitterConfig{ChunkSize: 256})
			if len(flat) == 0 || len(pc.Children) == 0 {
				t.Fatal("空分块")
			}
			total, located, n := 0, 0, utf8.RuneCountInString(final)
			blank := 0
			check := func(c chunker.Chunk) {
				if c.Start < 0 || c.End <= c.Start || c.End > n {
					t.Fatal("分块区间越界", c.Start, c.End, n)
				}
				if strings.TrimSpace(c.Content) == "" && strings.TrimSpace(string([]rune(final)[c.Start:c.End])) == "" {
					blank++
					return
				}
				total++
				if len(idx.Locators(c.Start, c.End)) > 0 {
					located++
				}
			}
			for _, c := range flat {
				check(c)
			}
			for _, c := range pc.Parents {
				check(c)
			}
			for _, c := range pc.Children {
				check(c.Chunk)
				if c.ParentIndex < -1 || c.ParentIndex >= len(pc.Parents) {
					t.Fatal("父块索引")
				}
			}
			if filepath.Base(path) == "census.json" {
				seen := 0
				for _, b := range r.SourceBlocks {
					if strings.HasSuffix(b.Locator.SourceID, ":r14-c7") {
						q := string([]rune(parsed)[b.Start:b.End])
						page := map[string]int{"73% Single Unit": 1, "27% Multi-Unit": 2}[q]
						loc := idx.Locators(b.Start, b.End)
						if page == 0 || len(loc) != 1 || loc[0].Page != page {
							t.Fatal("跨页单元格", b.Locator.SourceID, page, len(loc))
						}
						seen++
					}
				}
				if seen != 2 {
					t.Fatal("跨页来源丢失", seen)
				}
			}
			t.Logf("pages=%s sources=%d images=%d flat=%d parents=%d children=%d located=%d/%d", r.Metadata["pages"], len(r.SourceBlocks), len(stored), len(flat), len(pc.Parents), len(pc.Children), located, total)
			t.Logf("blank=%d", blank)
			if located != total {
				t.Error("存在无定位块")
			}
		})
	}
}

type mcSettings struct {
	interfaces.SystemSettingRepository
	cfg types.ParserEngineConfig
}

func (m mcSettings) Get(_ context.Context, k string) (*types.SystemSetting, error) {
	v, e := json.Marshal(m.cfg)
	return &types.SystemSetting{Key: k, Value: v}, e
}
func TestCompatibleImport(t *testing.T) {
	ctx := context.Background()
	cc := types.ChunkingConfig{ParserEngineRules: []types.ParserEngineRule{{FileTypes: []string{"png", "jpg", "jpeg"}, Engine: docparser.MinerUCompatibleEngineName}}}
	kb := &types.KnowledgeBase{ChunkingConfig: cc}
	for _, ft := range []string{"png", "jpg", "jpeg", "webp"} {
		eff, e := resolveFileImportProcessConfig(ctx, kb, ft, nil, nil)
		if (e == nil) != (ft != "webp") {
			t.Fatal(ft, e)
		}
		if ft != "webp" {
			if e = validateEffectiveProcessOverrides(eff, []string{ft}); e != nil {
				t.Fatal(e)
			}
			if e = (&knowledgeService{}).validateImageModel(ctx, kb, eff, ft); e != nil {
				t.Fatal(e)
			}
		}
	}
	if _, e := resolveFileImportProcessConfig(ctx, &types.KnowledgeBase{}, "png", nil, nil); e == nil {
		t.Fatal("默认图片校验失效")
	}
	yes := true
	if _, e := resolveFileImportProcessConfig(ctx, kb, "png", nil, &yes); e == nil {
		t.Fatal("追加多模态须配置 VLM")
	}
	for _, key := range []string{"mineru_compatible_base_url", "mineru_compatible_model", "mineru_compatible_api_key"} {
		if _, e := MergeParserEngineOverrides(nil, map[string]string{key: "x"}, cc, "png"); e == nil {
			t.Fatal(key)
		}
	}
	utils.SetSSRFWhitelistFromRaw("example.invalid")
	t.Cleanup(utils.ResetSSRFWhitelistForTest)
	cfg := types.ParserEngineConfig{MinerUCompatibleBaseURL: "https://example.invalid/v1", MinerUCompatibleModel: "MinerU-4.0", MinerUCompatibleAPIKey: "synthetic"}
	s := &knowledgeService{settings: mcSettings{cfg: cfg}}
	o := cfg.ToOverridesMap()
	if s.resolveDocReader(ctx, docparser.MinerUCompatibleEngineName, "png", false, o) == nil {
		t.Fatal("解析器创建失败")
	}
	k := &types.Knowledge{FileName: "sample.png", FilePath: "local://sample.png"}
	eff := types.EffectiveProcessConfig{ChunkingConfig: cc}
	if e := s.preflightReparseEngine(ctx, k, eff); e != nil {
		t.Fatal(e)
	}
	if e := (&knowledgeService{}).preflightReparseEngine(ctx, k, eff); e == nil {
		t.Fatal("缺配置仍通过重解析预检")
	}
	o["mineru_compatible_base_url"] = "https://example.invalid/other"
	if s.resolveDocReader(ctx, docparser.MinerUCompatibleEngineName, "png", false, o) != nil {
		t.Fatal("绑定不一致")
	}
}
