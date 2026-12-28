package docparser

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/utils"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompatibleProjectReplay(t *testing.T) {
	root := os.Getenv("MC_CASES")
	if root == "" {
		t.Skip("未提供回放数据")
	}
	raw, e := os.ReadFile(filepath.Join(root, "manifest.json"))
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Name, Input string
		Pages       []int
		Calls       []struct {
			Task, Reply   string
			Width, Height int
		}
	}
	if e = json.Unmarshal(raw, &cases); e != nil || len(cases) != 11 {
		t.Fatal("回放清单", e)
	}
	utils.SetSSRFWhitelistFromRaw("example.invalid")
	t.Cleanup(utils.ResetSSRFWhitelistForTest)
	for _, a := range cases {
		t.Run(a.Name, func(t *testing.T) {
			ctx := context.Background()
			input, e := os.ReadFile(filepath.Join(root, a.Input))
			if e != nil {
				t.Fatal(e)
			}
			ft := strings.TrimPrefix(filepath.Ext(a.Input), ".")
			cfg := types.ParserEngineConfig{MinerUCompatibleBaseURL: "https://example.invalid/v1", MinerUCompatibleModel: "MinerU-4.0", MinerUCompatibleAPIKey: "synthetic"}
			reader, e := NewReader(ctx, MinerUCompatibleEngineName, ft, false, ReaderDeps{Overrides: cfg.ToOverridesMap(), MinerUCompatibleKey: cfg.MinerUCompatibleAPIKey})
			if e != nil {
				t.Fatal(e)
			}
			r, release := AcquireParseSlot(ctx, reader)
			defer release()
			var steps []mcStep
			for _, s := range a.Calls {
				w, h := s.Width, s.Height
				// 独立回放记录的是原裁剪尺寸，项目推理前将短边放大到至少 28。
				if n := min(w, h); n > 0 && n < 28 {
					w, h = (w*28+n-1)/n, (h*28+n-1)/n
				}
				steps = append(steps, mcStep{s.Task, s.Reply, w, h})
			}
			r.(*mcReader).client.Transport = mcMock(t, steps).client.Transport
			res, e := r.Read(ctx, &types.ReadRequest{FileName: a.Input, FileType: ft, FileContent: input})
			if e != nil {
				t.Fatal(e)
			}
			md := res.MarkdownContent
			if res.Metadata["pages"] != fmt.Sprint(len(a.Pages)) {
				t.Fatal("页数")
			}
			end := 0
			rr := []rune(md)
			for _, s := range res.SourceBlocks {
				if s.Start < end || s.Start >= s.End || s.End > len(rr) || s.Locator.Page < 1 || s.Locator.Page > len(a.Pages) || len(s.Locator.BBox) != 4 {
					t.Fatal("来源区间")
				}
				end = s.End
			}
			switch a.Name {
			case "census":
				if len(res.SourceBlocks) != 768 || !strings.Contains(res.Metadata["p1-b1"], "rows=107 joins=7") {
					t.Fatal(res.Metadata)
				}
			case "timeline":
				if len(res.SourceBlocks) != 66 || !strings.Contains(res.Metadata["p1-b1"], "rows=32 joins=0") {
					t.Fatal(res.Metadata)
				}
			case "columns":
				last := -1
				for i := 1; i <= 4; i++ {
					for k := 1; k <= 6; k++ {
						key := fmt.Sprintf("%d.%d 本次记录", i, k)
						at := strings.Index(md, key)
						if at <= last || strings.Count(md, key) != 1 {
							t.Fatal(key)
						}
						last = at
					}
				}
			case "sample":
				if !strings.Contains(md, "282.00") || strings.Count(md, "<td>") != 16 {
					t.Fatal("采购单")
				}
			case "fixed":
				if strings.Contains(md, `\[`) || strings.Count(md, "$$") != 2 {
					t.Fatal("公式")
				}
			case "csb031":
				if len(res.ImageRefs) != 2 || strings.Contains(md, "11,72442.8") || strings.Count(md, "表格待复核") != 2 {
					t.Fatal("不可信表格混入正文")
				}
			case "liansheng":
				if len(res.ImageRefs) != 9 {
					t.Fatal("照片")
				}
			case "flow":
				if !strings.Contains(md, "```mermaid") || strings.Count(md, "-->") != 3 {
					t.Fatal("流程图")
				}
			case "bar":
				if !strings.Contains(md, "| Feb | 35 |") {
					t.Fatal("柱图")
				}
			case "maoming":
				if res.Metadata["p1"] != "blank" || !strings.Contains(md, "三、事故原因") {
					t.Fatal("扫描件")
				}
			case "HSE07":
				if !strings.Contains(md, "Bhopal") {
					t.Fatal("英文")
				}
			}
			// 只在指定实验目录时写出供服务层读取的中间结果。
			if dir := os.Getenv("MC_RESULTS"); dir != "" {
				if e = os.MkdirAll(dir, 0700); e != nil {
					t.Fatal(e)
				}
				var skip []bool
				var captions []string
				for _, im := range res.ImageRefs {
					captions = append(captions, im.ParserCaption)
					skip = append(skip, im.SkipMultimodal)
				}
				out, e := json.Marshal(struct {
					Result   *types.ReadResult
					Skip     []bool
					Captions []string
				}{res, skip, captions})
				if e != nil {
					t.Fatal(e)
				}
				if e = os.WriteFile(filepath.Join(dir, a.Name+".json"), out, 0600); e != nil {
					t.Fatal(e)
				}
			}
			t.Logf("pages=%d calls=%d sources=%d images=%d", len(a.Pages), len(steps), len(res.SourceBlocks), len(res.ImageRefs))
		})
	}
}
func TestCompatibleProbe(t *testing.T) {
	for _, s := range []string{"Document 6729", "Document 1000"} {
		r := mcMock(t, []mcStep{{mcDetect, "10 20 900 120text", 1036, 1036}, {mcText, s, 1036, 1036}})
		ok, _ := r.probe(context.Background())
		if ok != (s == "Document 6729") {
			t.Fatal(s)
		}
	}
}
func TestCompatibleContinuation(t *testing.T) {
	loc := func(n int) types.SourceLocator {
		return types.SourceLocator{Page: n, BBox: []float64{.1, .08, .9, .92}}
	}
	for _, q := range []struct {
		a, b string
		want bool
	}{{"时间\t动作\n12:00\t启用", "时间\t动作\n09:00\t停机", false}, {"时间\t动作\n12:00\t启用", "时间\t动作\n13:00\t停机", true}, {"编号\t金额\n1\t4", "编号\t金额\n\t200\n2\t300", false}, {"编号\t说明\n1\t初步", "编号\t说明\n\t核验\n2\t复查", true}} {
		a, b := mcStructured(q.a, loc(1)), mcStructured(q.b, loc(2))
		if a.join(b) != q.want {
			t.Fatal(q)
		}
	}
	if _, e := mcLayout("200 100 100 300text"); e == nil {
		t.Fatal("反向框")
	}
	if mcDescription("<|class_start|>chemical<|class_end|><|content_start|>guess<|content_end|>") != "" {
		t.Fatal("推断化学信息")
	}
}
