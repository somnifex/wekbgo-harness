package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"sort"
	"strings"
	"time"
)

// Apply both filters before limiting either candidate list. In particular
// filtering the K nearest vectors after the search loses sparse subfolders.
const scope = `SELECT c.id FROM chunks c JOIN docs d ON c.path=d.path
 WHERE d.path NOT IN (SELECT path FROM pending) AND (?='' OR substr(d.path,1,length(?)+1)=?||'/')
 AND (?='' OR EXISTS(SELECT 1 FROM json_each(d.tags) WHERE value=?))`

type ranks struct{ lex, vector int }

func (r ranks) score() float64 {
	var v float64
	if r.lex > 0 {
		v += .3 / float64(60+r.lex)
	}
	if r.vector > 0 {
		v += .7 / float64(60+r.vector)
	}
	return v * 61
}
func collect(ctx context.Context, tx *sql.Tx, q Query, query string, vector []byte, k int, best map[int64]ranks) error {
	fetch := func(stmt string, vec bool, args ...any) error {
		rows, e := tx.QueryContext(ctx, stmt, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			var id int64
			var score float64
			if e = rows.Scan(&id, &score); e != nil {
				return e
			}
			if vec && score >= 1 {
				continue
			}
			n++
			r := best[id]
			if vec {
				if r.vector == 0 || r.vector > n {
					r.vector = n
				}
			} else if r.lex == 0 || r.lex > n {
				r.lex = n
			}
			best[id] = r
		}
		return rows.Err()
	}
	f, t := q.Folder, q.Tag
	if expr := match(query); expr != "" {
		if e := fetch("SELECT rowid,bm25(lex,5,3,2,1) FROM lex WHERE lex MATCH ? AND rowid IN ("+scope+") ORDER BY 2,1 LIMIT ?", false, expr, f, f, f, t, t, k); e != nil {
			return e
		}
	}
	if len(vector) > 0 {
		return fetch("SELECT rowid,distance FROM ann WHERE embedding MATCH ? AND k=? AND rowid IN ("+scope+") ORDER BY distance", true, vector, k, f, f, f, t, t)
	}
	return nil
}
func (x *Index) Search(ctx context.Context, q Query) (r Result, err error) {
	start := time.Now()
	defer func() {
		x.queries.Add(1)
		x.micros.Add(uint64(time.Since(start).Microseconds()))
		if err != nil {
			x.failed.Add(1)
		}
	}()
	r, err = x.query(ctx, q)
	if errors.Is(err, ErrChanged) {
		return x.query(ctx, q)
	}
	return r, err
}

func (x *Index) query(ctx context.Context, q Query) (Result, error) {
	res := Result{Mode: "hybrid", Results: []Hit{}}
	if q.KeywordsOnly {
		res.Mode = "keyword"
	}
	q.Folder = strings.TrimSuffix(q.Folder, "/")
	q.Query = strings.TrimSpace(q.Query)
	if q.Query == "" || len(q.Query) > 8192 || q.Limit < 0 || q.Limit > 100 || q.Folder != "" && (!fs.ValidPath(q.Folder) || strings.Contains(q.Folder, "\\")) {
		return res, errors.New("检索范围或参数无效")
	}
	if q.Limit == 0 {
		q.Limit = 10
	}
	s, e := getState(ctx, x.db)
	if e != nil {
		return res, e
	}
	if s.Dim == 0 {
		return res, nil
	}
	if !q.KeywordsOnly && s.Profile != x.m.profile {
		return res, ErrProfile
	}
	inputs := []string{q.Query}
	seen := map[string]bool{q.Query: true}
	for _, v := range q.Extensions {
		v = strings.TrimSpace(v)
		if v != "" && !seen[v] && len(v) <= 8192 {
			inputs = append(inputs, v)
			seen[v] = true
		}
		if len(inputs) >= 4 {
			break
		}
	}
	vectors := make([][]byte, len(inputs))
	if !q.KeywordsOnly {
		begin := time.Now()
		vv, err := x.m.embedQuery(ctx, inputs)
		x.embeddingMicros.Add(uint64(time.Since(begin).Microseconds()))
		x.embeddingRequests.Add(1)
		if err != nil {
			x.embeddingErrors.Add(1)
			return res, err
		}
		if len(vv) != len(inputs) {
			return res, errors.New("查询向量数量不符")
		}
		for i, v := range vv {
			vectors[i], e = encode(v, s.Dim)
			if e != nil {
				return res, e
			}
		}
	}
	tx, e := x.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return res, e
	}
	defer tx.Rollback()
	current, e := getState(ctx, tx)
	if e != nil {
		return res, e
	}
	if s != current {
		return res, ErrChanged
	}
	best := map[int64]ranks{}
	k := max(32, 3*q.Limit)
	begin := time.Now()
	for i, v := range inputs {
		if e = collect(ctx, tx, q, v, vectors[i], k, best); e != nil {
			break
		}
	}
	x.recallMicros.Add(uint64(time.Since(begin).Microseconds()))
	if e != nil {
		return res, e
	}
	ids := make([]int64, 0, len(best))
	for id := range best {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := best[ids[i]].score(), best[ids[j]].score()
		if a == b {
			return ids[i] < ids[j]
		}
		return a > b
	})
	top := q.Limit
	if !q.KeywordsOnly && x.m.rankURL != "" {
		top = max(top, 30)
	}
	for _, id := range ids[:min(top, len(ids))] {
		var h Hit
		var raw string
		if e = tx.QueryRowContext(ctx, `SELECT c.path,d.revision,d.title,c.heading,c.page,c.sheet,c.body,c.first_line,c.last_line,c.start_pos,c.end_pos,
        coalesce(p.id,0), coalesce(p.body,''), coalesce(s.source,'{}') FROM chunks c JOIN docs d ON d.path=c.path
        LEFT JOIN sources s ON s.id=c.id LEFT JOIN parents p ON p.id=s.parent_id AND p.path=c.path WHERE c.id=?`, id).Scan(&h.Path, &h.Revision, &h.Title, &h.Heading, &h.Page, &h.Sheet, &h.Snippet, &h.StartLine, &h.EndLine, &h.Start, &h.End, &h.ParentID, &h.Context, &raw); e != nil {
			return res, e
		}
		if e = json.Unmarshal([]byte(raw), &h.Source); e != nil {
			return res, e
		}
		if h.Snippet == h.Context {
			h.Context = ""
		}
		r := best[id]
		h.Score = r.score()
		if r.lex > 0 {
			h.Channels = append(h.Channels, "keyword")
		}
		if r.vector > 0 {
			h.Channels = append(h.Channels, "vector")
		}
		res.Results = append(res.Results, h)
	}
	if e = tx.Commit(); e != nil {
		return res, e
	}
	if q.KeywordsOnly {
		res.Warning = "仅检索已索引且原文未变的内容，未执行向量检索或重排"
	} else if reranked, err := x.m.rerank(ctx, q.Query, res.Results); err != nil {
		res.Warning = "重排失败，已保留融合结果"
	} else {
		res.Results = reranked
	}
	res.Results = MergeAdjacent(res.Results)
	res.Results = res.Results[:min(len(res.Results), q.Limit)]
	current, e = getState(ctx, x.db)
	if e != nil {
		return Result{}, e
	}
	if current != s {
		return Result{}, ErrChanged
	}
	return res, nil
}
