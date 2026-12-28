package harness

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/progress"
	"github.com/somnifex/wekbgo/internal/harness/search"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"github.com/somnifex/wekbgo/internal/utils"
)

// 仅接受指定版本的公开样本，来源见 docs/harness/README.md。测试期间不下载或上传文档。
func TestWPSImport(t *testing.T) {
	dir := os.Getenv("WEKBGO_WPS_FIXTURES")
	if dir == "" {
		t.Skip("未指定 WPS 样本目录")
	}
	c := newCore(t)
	for _, sample := range []struct{ ext, digest, want string }{
		{"wps", "2f410e9ed7c7ba577d6d68d30e72770011a95f3b2c56f17002b4ef02947aa654", "EVA_MODELS/speech2text"},
		{"et", "6068b7c36ff83b9ac209b5fcb99deb4589466980b6c4bea29ad8d5545fbe3a0c", "QML_IMPORT_NAME"},
		{"dps", "c2abf8e975310db8bee20041a8c05d44a0ab2c160b7426b23e25ae09cedf44ed", "hf-mirror.com"},
	} {
		t.Run(sample.ext, func(t *testing.T) {
			file := "测试." + sample.ext
			data, err := os.ReadFile(filepath.Join(dir, file))
			if err != nil {
				t.Fatal(err)
			}
			if vault.Hash(data) != sample.digest {
				t.Fatal("样本版本不匹配")
			}
			if err := c.store.WriteFile(file, data, 0600); err != nil {
				t.Fatal(err)
			}
			got := call(t, c, "import", result{"path": file})
			if got["path"] != file || got["revision"] != sample.digest || got["indexed"] != true {
				t.Fatal(got)
			}
			raw, err := c.store.Cache(file)
			var doc parser.Artifact
			if err != nil || json.Unmarshal(raw, &doc) != nil || doc.Hash != sample.digest {
				t.Fatal("转换后的来源版本不匹配", err)
			}
			for _, p := range doc.Pages {
				if strings.Contains(p.Text, sample.want) {
					read := call(t, c, "read", result{"path": file, "page": p.Number, "revision": sample.digest})
					if !strings.Contains(read["content"].(string), sample.want) {
						t.Fatal("回读正文不匹配")
					}
					t.Logf("%d 页，回读第 %d 页", len(doc.Pages), p.Number)
					return
				}
			}
			t.Fatal("缺少样本文本", len(doc.Pages))
		})
	}
}

func TestLegacyImportKeepsLastResult(t *testing.T) {
	c := newCore(t)
	utils.SetSSRFWhitelistFromRaw("127.0.0.1")
	t.Cleanup(utils.ResetSSRFWhitelistForTest)
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			http.NotFound(w, r)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/file_parse" || !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			t.Error("请求无效")
			http.Error(w, "invalid", 400)
			return
		}
		switch count.Add(1) {
		case 1:
			fmt.Fprintf(w, `{"results":{"document":{"md_content":"设备编号 AA127\n![](images/a.png)","images":{"images/a.png":"%s"}}}}`, base64.StdEncoding.EncodeToString(img.Bytes()))
		case 2:
			fmt.Fprint(w, `{"results":{"document":`)
		default:
			fmt.Fprint(w, `{"results":{"document":{"md_content":"![](a.png)","images":{"a.png":"dGV4dA=="}}}}`)
		}
	}))
	defer srv.Close()
	for k, v := range map[string]string{"WEKBGO_ROOT": t.TempDir(), "WEKBGO_PARSER": "mineru", "WEKBGO_MINERU_MODE": "self", "WEKBGO_MINERU_URL": srv.URL, "WEKBGO_PARSE_ALL": "true", "WEKBGO_ALLOW_REMOTE_PARSE": "true"} {
		t.Setenv(k, v)
	}
	const file = "验收.pdf"
	if err := c.store.WriteFile(file, []byte("%PDF-1.7"), 0600); err != nil {
		t.Fatal(err)
	}
	in := result{"path": file}
	call(t, c, "import", in)
	old, err := c.store.Cache(file)
	if err != nil || !bytes.Contains(old, []byte("wekbgo://document/")) {
		t.Fatal(err, string(old))
	}
	raw, _ := json.Marshal(in)
	for i := 0; i < 2; i++ {
		calls := 0
		ctx := progress.With(t.Context(), func(event progress.Event) { calls += event.Calls })
		if _, err := c.Run(ctx, "kb_import", raw); err == nil || calls != 1 {
			t.Fatal("异常结果未拦截")
		}
		now, err := c.store.Cache(file)
		if err != nil || !bytes.Equal(old, now) {
			t.Fatal("旧结果被覆盖")
		}
		got, err := c.index.Search(t.Context(), search.Query{Query: "AA127", KeywordsOnly: true})
		if err != nil || len(got.Results) == 0 {
			t.Fatal(err, got)
		}
	}
}
func TestContinuationSearchAndRead(t *testing.T) {
	c := newCore(t)
	ctx := t.Context()
	const file = "跨页.pdf"
	data := []byte("%PDF-1.7")
	if err := c.store.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	header := []string{"编号", "描述", "金额"}
	layout := parser.TableLayout{Box: []float64{.1, .1, .9, .9}, Columns: []float64{.1, .4, .8}, Title: "日报"}
	doc, err := (parser.Artifact{Hash: vault.Hash(data), Version: 1, Pages: []parser.Page{
		{Number: 1, Text: "12 液位联锁 0", Tables: [][][]string{{header, {"12", "液位联锁", "0"}}}, Layouts: []parser.TableLayout{layout}},
		{Number: 2, Text: "关闭进料阀\n13 清洗 12", Tables: [][][]string{{header, {"", "关闭进料阀", ""}, {"13", "清洗", "12"}}}, Layouts: []parser.TableLayout{layout}},
	}}).Finalize(ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(doc)
	if err = c.store.PutCache(file, raw); err != nil {
		t.Fatal(err)
	}
	d, _, err := c.prepare(ctx, args{Path: file}, data, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.index.Upsert(ctx, d); err != nil {
		t.Fatal(err)
	}
	for _, keyword := range []bool{true, false} {
		got, err := c.index.Search(ctx, search.Query{Query: "关闭进料阀", KeywordsOnly: keyword, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, hit := range got.Results {
			if len(hit.CellParts) != 2 {
				continue
			}
			found = true
			if hit.Page != 2 || hit.CellParts[0].Page != 1 || hit.CellParts[1].Page != 2 || hit.Cells[1] != "关闭进料阀" || !strings.Contains(hit.Snippet, "液位联锁关闭进料阀") {
				t.Fatal(hit)
			}
			for _, part := range hit.CellParts {
				r := call(t, c, "read", result{"path": file, "page": part.Page, "revision": hit.Revision})
				if !strings.Contains(r["content"].(string), part.Text) {
					t.Fatal(r)
				}
			}
		}
		if !found {
			t.Fatal("缺少续格来源", got)
		}
	}
}
