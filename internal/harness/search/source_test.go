package search

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestNormalizedEmbeddingOffsets(t *testing.T) {
	text := "# 标题\r\n" + strings.Repeat("设", 638) + "📖\r\n第三行\r\n"
	chunks, err := split(sample("测试.md", text))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range chunks {
		if c.Snippet != string([]rune(text)[c.Start:c.End]) || strings.Contains(c.input, "\r") || c.StartLine != 1+strings.Count(string([]rune(text)[:c.Start]), "\n") {
			t.Fatal(c)
		}
	}
}
func TestUpgradeCache(t *testing.T) {
	x := setup(t)
	_, err := x.db.Exec(`CREATE TABLE previous_vectors(input_hash BLOB PRIMARY KEY,embedding BLOB NOT NULL) WITHOUT ROWID;
 INSERT INTO previous_model VALUES(1,'old',3);INSERT INTO previous_vectors VALUES(X'00',X'01');PRAGMA user_version=2;`)
	must(t, err)
	must(t, x.init())
	var n int
	must(t, x.db.QueryRow("SELECT count(*) FROM build_cache WHERE profile='old'").Scan(&n))
	if n != 1 {
		t.Fatal(n)
	}
}
func TestSheetSource(t *testing.T) {
	page := Page{Page: 1, Tables: [][][]string{{{"项目", "价格", ""}, {"", "进", "出"}, {"甲", "1", "2"}, {"", "3", "4"}}}, Headers: []string{"项目", "价格 / 进", "价格 / 出"}, HeaderRows: 2, Inherited: map[int]map[int]string{4: {1: "甲"}}}
	rows, err := extraChunks(Document{}, page)
	if err != nil || len(rows) != 2 || rows[1].Row != 4 || rows[1].Cells[0] != "" || !strings.Contains(rows[1].Snippet, "甲") || !strings.Contains(rows[1].Snippet, "价格 / 进=3") {
		t.Fatal(err, rows)
	}
}
func TestParentsAndOrphans(t *testing.T) {
	x := setup(t)
	ctx := t.Context()
	d := sample("指南.md", "# 检修\n首段注释"+strings.Repeat("阀", 370)+"\n\n末段记录"+strings.Repeat("泵", 200))
	must(t, x.Upsert(ctx, d))
	a := func(query string) Hit {
		r, e := x.Search(ctx, Query{Query: query, KeywordsOnly: true})
		must(t, e)
		if len(r.Results) != 1 {
			t.Fatal(r)
		}
		return r.Results[0]
	}
	first, last := a("首段"), a("末段")
	if first.ParentID == 0 || first.ParentID != last.ParentID || first.Context != d.Pages[0].Text || first.Heading != "检修" || last.Heading != first.Heading {
		t.Fatal(first, last)
	}
	_, e := x.db.Exec("DELETE FROM parents")
	must(t, e)
	orphan := a("末段")
	if orphan.Context != "" || orphan.ParentID != 0 || orphan.Snippet != last.Snippet {
		t.Fatal(orphan)
	}
}

func TestPendingRevision(t *testing.T) {
	x := setup(t)
	ctx := t.Context()
	d := sample("报告.md", "旧金额")
	must(t, x.Upsert(ctx, d))
	d.Revision = "r2"
	d.Pages[0].Review = true
	if err := x.Upsert(ctx, d); err == nil {
		t.Fatal("错误版本必须拒绝")
	}
	r, e := x.Search(ctx, Query{Query: "旧金额"})
	must(t, e)
	if len(r.Results) != 0 {
		t.Fatal(r)
	}
	r, e = x.Search(ctx, Query{Query: "旧金额", Folder: "资料"})
	must(t, e)
	if len(r.Results) != 0 {
		t.Fatal("受限检索暴露了待发布版本", r)
	}
	state, e := x.Inspect(ctx)
	must(t, e)
	if state["pending"] != 1 || state["queries"] != uint64(2) {
		t.Fatal(state)
	}
	versions, e := x.Versions(ctx)
	must(t, e)
	if v, ok := versions[d.Path]; !ok || v != "" {
		t.Fatal(versions)
	}
	d.Pages[0].Review = false
	d.Pages[0].Text = "新金额"
	must(t, x.Upsert(ctx, d))
	state, e = x.Inspect(ctx)
	must(t, e)
	if state["pending"] != 0 {
		t.Fatal(state)
	}
	r, e = x.Search(ctx, Query{Query: "新金额"})
	must(t, e)
	if len(r.Results) != 1 || r.Results[0].Revision != "r2" {
		t.Fatal(r)
	}
	must(t, x.Remove(ctx, d.Path))
}
func TestRepeatedTableRows(t *testing.T) {
	x := setup(t)
	d := sample("原件.pdf", "检查记录")
	p := &d.Pages[0]
	p.Page = 1
	p.Tables = [][][]string{{{"设备", "次数"}, {"进料阀", "12"}, {"进料阀", "12"}}}
	p.Geometry = []TableGeometry{{Box: []float64{.1, .1, .9, .9}, Cells: [][][]float64{nil, {{.1, .3, .5, .6}, {.5, .3, .9, .6}}, {{.1, .6, .5, .9}, {.5, .6, .9, .9}}}}}
	must(t, x.Upsert(t.Context(), d))
	for _, keyword := range []bool{true, false} {
		res, e := x.Search(t.Context(), Query{Query: "进料阀", KeywordsOnly: keyword})
		must(t, e)
		seen := map[int]bool{}
		for _, h := range res.Results {
			if h.Kind != "table" {
				continue
			}
			if h.Table != 1 || h.Row < 2 || h.Row > 3 || len(h.Box) != 0 || len(h.TableBox) != 4 || !reflect.DeepEqual(h.CellBoxes, p.Geometry[0].Cells[h.Row-1]) {
				t.Fatal(h)
			}
			seen[h.Row] = true
		}
		if len(seen) != 2 {
			t.Fatal(keyword, res)
		}
	}
	geom := p.Geometry[0]
	geom.Cells[1][0] = geom.Box
	box, cells := tablePosition(geom, p.Tables[0], 1)
	if len(box) != 4 || cells != nil {
		t.Fatal("整表位置误用作单元格")
	}
}

func TestRowsAndRegions(t *testing.T) {
	x := setup(t)
	ctx := t.Context()
	d := sample("报表.pdf", "年度指标")
	p := &d.Pages[0]
	p.Page = 2
	p.Tables = [][][]string{{{"项目", "2024（万元）", "2025（万元）"}, {"净利润", "", "410"}, {"不完整行", "10"}}}
	caption := Region{Kind: "caption", Box: []float64{.1, .2, .4, .5}, Text: "管路布置", Attachment: "fig2"}
	p.Regions = []Region{caption, caption, {Attachment: "fig3"}, {Kind: "formula", Text: "a+b=c"}, {Text: "不明确识别", Review: true}}
	must(t, x.Upsert(ctx, d))
	r, e := x.Search(ctx, Query{Query: "净利润", KeywordsOnly: true})
	must(t, e)
	if len(r.Results) != 1 {
		t.Fatal(r)
	}
	h := r.Results[0]
	if h.Kind != "table" || h.Row != 2 || h.Page != 2 || h.Table != 1 || h.Cells[1] != "" || !strings.Contains(h.Snippet, "2025（万元）=410") {
		t.Fatal(h)
	}
	r, e = x.Search(ctx, Query{Query: "管路", KeywordsOnly: true})
	must(t, e)
	if len(r.Results) != 1 || !reflect.DeepEqual(r.Results[0].Box, caption.Box) || r.Results[0].Attachment != "fig2" {
		t.Fatal(r)
	}
	var n int
	must(t, x.db.QueryRow("SELECT count(*) FROM attachments").Scan(&n))
	if n != 1 {
		t.Fatal(n)
	}
	must(t, x.Remove(ctx, d.Path))
	must(t, x.db.QueryRow("SELECT (SELECT count(*) FROM attachments)+(SELECT count(*) FROM sources)+(SELECT count(*) FROM parents)").Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
}
func TestOverlap(t *testing.T) {
	a := Hit{Path: "A", Revision: "rev", Page: 1, Snippet: "第一句。第二句。", End: 8}
	b := a
	b.Snippet = "第二句。第三句。"
	b.Start = 4
	b.End = 12
	merged := MergeAdjacent([]Hit{b, a})
	if len(merged) != 1 || merged[0].Snippet != "第一句。第二句。第三句。" || len(merged[0].Sources) != 2 {
		t.Fatal(merged)
	}
	for _, test := range []func(*Hit){func(h *Hit) { h.Page = 2 }, func(h *Hit) { h.Revision = "r2" }, func(h *Hit) { h.Path = "B" }, func(h *Hit) { h.Snippet = "不同句。第三句。" }} {
		c := b
		test(&c)
		if len(MergeAdjacent([]Hit{a, c})) != 2 {
			t.Fatal(c)
		}
	}
}
func TestRebuildFromAndRollback(t *testing.T) {
	x := setup(t)
	ctx := t.Context()
	initial := []Document{sample("保留.md", "资料甲"), sample("更名.md", "资料乙"), sample("删除.md", "资料丙")}
	must(t, x.Rebuild(ctx, initial))
	latest := []Document{initial[0], sample("更名后.md", "资料乙"), sample("新增.md", "新增资料")}
	latest[0].Revision = "r2"
	n := 0
	original := x.m
	x.m.profile = "other"
	must(t, x.RebuildFrom(ctx, func(context.Context) ([]Document, error) {
		n++
		if n == 1 {
			return initial, nil
		}
		return latest, nil
	}))
	if n != 4 {
		t.Fatal(n)
	}
	var lex, ann int
	must(t, x.db.QueryRowContext(ctx, `SELECT count(*) FROM previous_lex WHERE previous_lex MATCH ?`, match("资料丙")).Scan(&lex))
	must(t, x.db.QueryRowContext(ctx, `SELECT count(*) FROM previous_ann WHERE embedding MATCH (SELECT embedding FROM previous_ann LIMIT 1) AND k=3`).Scan(&ann))
	if lex == 0 || ann != 3 {
		t.Fatal(lex, ann)
	}
	v, e := x.Versions(ctx)
	must(t, e)
	if len(v) != 3 || v["删除.md"] != "" || v["更名后.md"] == "" || v["保留.md"] != "r2" {
		t.Fatal(v)
	}
	added := sample("切换后.md", "回退后保留")
	must(t, x.Upsert(ctx, added))
	latest = append(latest, added)
	if x.Rollback(ctx, latest) == nil {
		t.Fatal("不同模型不得回退")
	}
	x.m = original
	must(t, x.Rollback(ctx, latest))
	r, e := x.Search(ctx, Query{Query: "回退后", KeywordsOnly: true})
	must(t, e)
	if len(r.Results) != 1 || r.Results[0].Path != added.Path {
		t.Fatal(r)
	}
	n = 0
	e = x.RebuildFrom(ctx, func(context.Context) ([]Document, error) {
		n++
		if n%2 == 0 {
			return initial, nil
		}
		return latest, nil
	})
	if !errors.Is(e, ErrChanged) {
		t.Fatal(e)
	}
	v, e = x.Versions(ctx)
	must(t, e)
	if len(v) != 4 {
		t.Fatal(v)
	}
}
