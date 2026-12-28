package search

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
)

// Snapshot must return a complete, current inventory. RebuildFrom rescans after
// embedding, because the vault can be edited while remote requests are in flight.
type Snapshot func(context.Context) ([]Document, error)

func fingerprint(docs []Document) (map[string][32]byte, error) {
	keys := make(map[string][32]byte, len(docs))
	for _, d := range docs {
		if _, ok := keys[d.Path]; ok {
			return nil, errors.New("重建清单中文档重复")
		}
		encoded, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		keys[d.Path] = sha256.Sum256(encoded)
	}
	return keys, nil
}

func (x *Index) RebuildFrom(ctx context.Context, scan Snapshot) error {
	if scan == nil {
		return errors.New("缺少知识库扫描函数")
	}
	if err := x.mu.Acquire(ctx, 1); err != nil {
		return err
	}
	defer x.mu.Release(1)
	for range 4 {
		s, err := getState(ctx, x.db)
		if err != nil {
			return err
		}
		docs, err := scan(ctx)
		if err != nil {
			return err
		}
		first, err := fingerprint(docs)
		if err != nil {
			return err
		}
		verify := func() error {
			latest, err := scan(ctx)
			if err != nil {
				return err
			}
			current, err := fingerprint(latest)
			if err != nil {
				return err
			}
			if !maps.Equal(first, current) {
				return ErrChanged
			}
			return nil
		}
		err = x.publish(ctx, docs, true, s, verify)
		if !errors.Is(err, ErrChanged) {
			return err
		}
	}
	return ErrChanged
}

// Prior vectors are identified by the exact embedding input, never by path.
// Keeping a single generation allows a rollback to reapply renames and mix in
// new documents without resurrecting text removed since the previous build.
func backup(ctx context.Context, tx *sql.Tx, s state) error {
	if _, e := tx.ExecContext(ctx, "DELETE FROM previous_model; DELETE FROM previous_chunks; DELETE FROM previous_lex; DROP TABLE IF EXISTS previous_ann"); e != nil {
		return e
	}
	if s.Dim == 0 {
		return nil
	}
	if _, e := tx.ExecContext(ctx, "INSERT INTO previous_model VALUES(1,?,?)", s.Profile, s.Dim); e != nil {
		return e
	}
	if s.Dim < 1 || s.Dim > 8192 {
		return ErrProfile
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`CREATE VIRTUAL TABLE previous_ann USING vec0(embedding float[%d] distance_metric=cosine);
 INSERT INTO previous_chunks SELECT id,input_hash FROM chunks;
 INSERT INTO previous_lex(rowid,title,heading,tags,body) SELECT rowid,title,heading,tags,body FROM lex;
 INSERT INTO previous_ann(rowid,embedding) SELECT rowid,embedding FROM ann;`, s.Dim)); err != nil {
		return err
	}
	var missing int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM previous_chunks WHERE id NOT IN(SELECT rowid FROM previous_lex) OR id NOT IN(SELECT rowid FROM previous_ann WHERE length(embedding)=?)`, s.Dim*4).Scan(&missing); err != nil {
		return err
	}
	if missing != 0 {
		// 重建仍须能够修复缺失的索引，残缺的前代不可回退。
		_, err := tx.ExecContext(ctx, "DELETE FROM previous_model; DELETE FROM previous_chunks; DELETE FROM previous_lex; DROP TABLE previous_ann")
		return err
	}
	return nil
}

// Rollback requires reopening the same index with the previous model settings.
// The caller supplies the current source documents, not a historical copy.
func (x *Index) Rollback(ctx context.Context, currentDocs []Document) error {
	if err := x.mu.Acquire(ctx, 1); err != nil {
		return err
	}
	defer x.mu.Release(1)
	s, e := getState(ctx, x.db)
	if e != nil {
		return e
	}
	var dim int
	var profile string
	if e = x.db.QueryRowContext(ctx, "SELECT profile,dim FROM previous_model WHERE id=1").Scan(&profile, &dim); e != nil {
		return fmt.Errorf("无法读取上一代模型 %w", e)
	}
	if profile != x.m.profile {
		return errors.New("请先选择上一代嵌入模型")
	}
	probe, e := x.m.embedQuery(ctx, []string{"检查模型可用性"})
	if e != nil {
		return e
	}
	if len(probe) != 1 {
		return errors.New("无法验证上一代模型")
	}
	if _, e = encode(probe[0], dim); e != nil {
		return e
	}
	var hasPrevious bool
	if e = x.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='previous_ann')").Scan(&hasPrevious); e != nil {
		return e
	}
	if hasPrevious {
		if _, e = x.db.ExecContext(ctx, `INSERT OR REPLACE INTO build_cache SELECT p.profile,c.input_hash,a.embedding FROM previous_model p CROSS JOIN previous_chunks c JOIN previous_ann a ON a.rowid=c.id WHERE p.profile=? AND p.dim=?`, profile, dim); e != nil {
			return e
		}
	}
	return x.publish(ctx, currentDocs, true, s, nil)
}

func verifyPublished(ctx context.Context, tx *sql.Tx, docs []prepared, dim int) error {
	n := 0
	for _, b := range docs {
		n += len(b.chunks)
	}
	var count int
	if e := tx.QueryRowContext(ctx, "SELECT count(*) FROM docs").Scan(&count); e != nil {
		return e
	}
	if count != len(docs) {
		return errors.New("索引文档数量不一致")
	}
	if n == 0 {
		return nil
	}
	for _, table := range []string{"chunks", "sources", "lex", "ann"} {
		if e := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count); e != nil {
			return e
		}
		if count != n {
			return errors.New("索引分块数量不一致")
		}
	}
	if e := tx.QueryRowContext(ctx, `SELECT count(*) FROM chunks WHERE id NOT IN(SELECT rowid FROM ann WHERE length(embedding)=?) OR id NOT IN(SELECT rowid FROM lex)`, dim*4).Scan(&count); e != nil {
		return e
	}
	if count > 0 {
		return errors.New("索引向量与分块未对齐")
	}
	return nil
}
