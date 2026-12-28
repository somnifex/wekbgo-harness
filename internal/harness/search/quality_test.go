package search

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// All examples are synthetic. Each answer has exactly one relevant document.
// Calibration uses dedicated documents that never appear in the measured corpus.
func evaluationCorpus() []Document {
	texts := []string{
		"离心泵出口压力波动时应检查吸入管是否堵塞。",
		"地下车库禁止停放机动车，违者拖移。",
		"|品名|单价（元）|\n|---|---|\n|温度计|128|\n|压力表|312|",
		"~~~go\nfunc FlushMetrics() { store.Sync() }\n~~~",
		"劳动合同终止时，职员需归还门禁卡。",
		"控制柜出现异常噪音，排查散热风扇。",
		"年度培训计划在十二月提交。",
		"液位传感器量程为五米。",
		"止回阀用于避免管道内液体倒流。",
		"仓库盘点采用条码扫描。",
		"食堂周三供应素面。",
		"数据库备份在凌晨三点执行。",
		"换热器压差上升可能是结垢。",
		"会议室投影仪使用前需要预约。",
		"雨季对排水沟进行清淤。",
		"电缆桥架安装应留出检修空间。",
	}
	var docs []Document
	for i, text := range texts {
		docs = append(docs, Document{Path: fmt.Sprintf("d%02d.md", i), Revision: "1", Pages: []Page{{Page: i + 1, Text: text}}})
	}
	return docs
}

// Reuse the engine's vector-only candidate path. An empty lexical expression
// keeps BM25 out of the ranking. Fetch source coordinates before scoring.
func vectorResults(t *testing.T, x *Index, q string) []Hit {
	t.Helper()
	ctx := t.Context()
	v, e := x.m.embed(ctx, []string{q})
	must(t, e)
	state, e := getState(ctx, x.db)
	must(t, e)
	encoded, e := encode(v[0], state.Dim)
	must(t, e)
	tx, e := x.db.BeginTx(ctx, nil)
	must(t, e)
	defer tx.Rollback()
	best := map[int64]ranks{}
	must(t, collect(ctx, tx, Query{}, "", encoded, 32, best))
	hits := make([]Hit, min(len(best), 10))
	for id, r := range best {
		if r.vector > len(hits) {
			continue
		}
		h := &hits[r.vector-1]
		must(t, tx.QueryRowContext(ctx, "SELECT path,page FROM chunks WHERE id=?", id).Scan(&h.Path, &h.Page))
	}
	return hits
}

// WEKBGO_QUALITY_MODEL=1 opts into the configured model, including network
// calls for remote providers. Re-ranking is disabled for all three baselines.
func TestHybridQuality(t *testing.T) {
	learned := os.Getenv("WEKBGO_QUALITY_MODEL") == "1"
	if !learned {
		t.Setenv("WEKBGO_EMBEDDING_PROVIDER", "local")
		t.Setenv("WEKBGO_EMBEDDING_PACKAGE", "")
	}
	t.Setenv("WEKBGO_RERANK_URL", "")
	x := openTest(t, filepath.Join(t.TempDir(), "quality.sqlite"))
	if learned && x.m.provider == "local" && x.m.pkg == "" {
		t.Fatal("真实模型评测需要设置本地模型包或嵌入服务")
	}
	ctx := t.Context()
	if learned && x.m.pkg != "" {
		prefix := strings.Repeat("压", 510)
		vectors, err := onnx(ctx, x.m.pkg, []string{prefix + "设备报警", prefix + "地理地图"})
		must(t, err)
		if slices.Equal(vectors[0], vectors[1]) {
			t.Fatal("长输入的第二个分词窗口未生效")
		}
	}
	must(t, x.Upsert(ctx, Document{Path: "warmup.md", Revision: "1", Pages: []Page{{Page: 1, Text: "校准样本"}}}))
	warm, e := x.Search(ctx, Query{Query: "校准样本"})
	must(t, e)
	if len(warm.Results) != 1 {
		t.Fatal("校准查询未命中")
	}
	docs := evaluationCorpus()
	must(t, x.Rebuild(ctx, docs))
	cases := []struct {
		name, query string
		doc         int
	}{
		{"中文", "离心泵出口压力波动", 0},
		{"同义改写", "汽车能否泊在负一层", 1},
		{"表格", "温度计单价", 2},
		{"代码", "FlushMetrics", 3},
		{"改写", "离职后需要交回哪种证件", 4},
		{"无答案", "南极帝企鹅孵化期", -1},
	}
	var recall, ndcg [3]float64
	var n float64
	for _, c := range cases {
		lex, e := x.Search(ctx, Query{Query: c.query, KeywordsOnly: true})
		must(t, e)
		hybrid, e := x.Search(ctx, Query{Query: c.query})
		must(t, e)
		results := [3][]Hit{lex.Results, vectorResults(t, x, c.query), hybrid.Results}
		if c.doc < 0 {
			t.Logf("无答案样本候选数 keyword=%d vector=%d hybrid=%d", len(results[0]), len(results[1]), len(results[2]))
			continue
		}
		n++
		target := docs[c.doc]
		var rank [3]int
		for i, hits := range results {
			rank[i] = 1 + slices.IndexFunc(hits, func(h Hit) bool { return h.Path == target.Path && h.Page == target.Pages[0].Page })
			if rank[i] != 0 {
				recall[i]++
				ndcg[i] += 1 / math.Log2(1+float64(rank[i]))
			}
		}
		t.Logf("%s 名次 keyword/vector/hybrid=%v，0 表示未命中", c.name, rank)
		if c.doc == 1 && (rank[0] != 0 || learned && rank[1] == 0) {
			t.Errorf("无关键词重合案例未达到要求 %v", rank)
		}
	}
	if n == 0 {
		t.Fatal("空评测集")
	}
	for i, mode := range []string{"keyword", "vector", "hybrid"} {
		t.Logf("%s %s %s Recall@10=%.4f nDCG@10=%.4f", x.m.provider, x.m.name, mode, recall[i]/n, ndcg[i]/n)
	}
	if recall[2] < 3 || learned && (recall[2] < max(recall[0], recall[1]) || ndcg[2] < max(ndcg[0], ndcg[1])) {
		t.Error("混合检索未达到召回或排序验收要求")
	}
}
