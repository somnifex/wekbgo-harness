package search

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	vec "github.com/asg017/sqlite-vec-go-bindings/cgo"
	"github.com/mattn/go-sqlite3"
	"golang.org/x/sync/semaphore"

	"github.com/somnifex/wekbgo/internal/harness/progress"
)

var register = sync.OnceFunc(vec.Auto)
var ErrChanged = errors.New("索引正在更新，请重试")
var ErrProfile = errors.New("嵌入模型已切换，请重建知识库索引")

// sqlite-vec 在新建影子表失败时会将 SQLITE_FULL 包装成 SQLITE_ERROR。
func IsFull(err error) bool {
	var dbErr sqlite3.Error
	return errors.As(err, &dbErr) && (dbErr.Code == sqlite3.ErrFull ||
		dbErr.Code == sqlite3.ErrError && strings.HasSuffix(dbErr.Error(), ": database or disk is full"))
}

type Index struct {
	db                                                                *sql.DB
	m                                                                 model
	mu                                                                *semaphore.Weighted
	queries, failed, micros                                           atomic.Uint64
	embeddingRequests, embeddingErrors, embeddingMicros, recallMicros atomic.Uint64
}
type state struct {
	Profile        string
	Dim, Watermark int
}
type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func getState(ctx context.Context, r reader) (s state, err error) {
	err = r.QueryRowContext(ctx, "SELECT profile,dim,watermark FROM search_state WHERE id=1").Scan(&s.Profile, &s.Dim, &s.Watermark)
	return
}
func Open(path string) (*Index, error) {
	m, err := fromEnv()
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(abs), "/")}).String() + "?_journal_mode=WAL&_busy_timeout=5000&_foreign_keys=on&_synchronous=NORMAL"
	register()
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(3)
	idx := &Index{db: db, m: m, mu: semaphore.NewWeighted(1)}
	if err = idx.init(); err != nil {
		db.Close()
		return nil, err
	}
	return idx, nil
}
func (x *Index) Close() error { return x.db.Close() }
func (x *Index) init() error {
	var available bool
	if err := x.db.QueryRow(`SELECT sqlite_compileoption_used('ENABLE_FTS5') AND vec_version()<>'' AND EXISTS(SELECT 1 FROM pragma_module_list WHERE name='vec0')`).Scan(&available); err != nil {
		return err
	}
	if !available {
		return errors.New("SEARCH_RUNTIME_MISSING 需要 sqlite_fts5 和 sqlite-vec")
	}
	var mode string
	if err := x.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		return err
	}
	if mode != "wal" {
		return errors.New("索引需要 SQLite WAL 模式")
	}
	tx, err := x.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 3 {
		return errors.New("索引版本过新，请升级插件")
	}
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS search_state(id INTEGER PRIMARY KEY CHECK(id=1),profile TEXT NOT NULL,dim INTEGER NOT NULL,watermark INTEGER NOT NULL);
 INSERT OR IGNORE INTO search_state VALUES(1,'',0,0);
 CREATE TABLE IF NOT EXISTS docs(path TEXT PRIMARY KEY,revision TEXT NOT NULL,title TEXT NOT NULL,tags TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS pending(path TEXT PRIMARY KEY,revision TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS chunks(id INTEGER PRIMARY KEY,path TEXT REFERENCES docs(path) ON DELETE CASCADE,heading TEXT,page INTEGER,sheet TEXT,body TEXT,first_line INTEGER,last_line INTEGER,start_pos INTEGER,end_pos INTEGER,input_hash BLOB);
 CREATE INDEX IF NOT EXISTS chunk_paths ON chunks(path);
 CREATE INDEX IF NOT EXISTS chunk_cache ON chunks(input_hash);
 CREATE TABLE IF NOT EXISTS parents(id INTEGER PRIMARY KEY,path TEXT REFERENCES docs(path) ON DELETE CASCADE,body TEXT);
 CREATE INDEX IF NOT EXISTS parent_paths ON parents(path);
 CREATE TABLE IF NOT EXISTS sources(id INTEGER PRIMARY KEY REFERENCES chunks(id) ON DELETE CASCADE,parent_id INTEGER REFERENCES parents(id) ON DELETE SET NULL,source TEXT);
 CREATE INDEX IF NOT EXISTS parent_sources ON sources(parent_id);
 CREATE TABLE IF NOT EXISTS attachments(path TEXT REFERENCES docs(path) ON DELETE CASCADE,page INTEGER,attachment TEXT,PRIMARY KEY(path,page,attachment));
 CREATE TABLE IF NOT EXISTS previous_model(id INTEGER PRIMARY KEY CHECK(id=1),profile TEXT NOT NULL,dim INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS previous_chunks(id INTEGER PRIMARY KEY, input_hash BLOB NOT NULL);
 CREATE VIRTUAL TABLE IF NOT EXISTS previous_lex USING fts5(title,heading,tags,body);
 CREATE TABLE IF NOT EXISTS build_cache(profile TEXT, input_hash BLOB, embedding BLOB NOT NULL, PRIMARY KEY(profile, input_hash)) WITHOUT ROWID;
 CREATE VIRTUAL TABLE IF NOT EXISTS lex USING fts5(title,heading,tags,body);
 PRAGMA user_version=3;`)
	if err != nil {
		return err
	}
	if version == 2 {
		// 旧版回退缓存不含可引用的原文，迁移时只保留可复用向量。
		if _, err = tx.Exec(`INSERT OR IGNORE INTO build_cache SELECT p.profile,v.input_hash,v.embedding FROM previous_model p CROSS JOIN previous_vectors v;
 DROP TABLE previous_vectors;`); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (x *Index) Versions(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	rows, e := x.db.QueryContext(ctx, "SELECT d.path, CASE WHEN p.path IS NULL THEN d.revision ELSE '' END FROM docs d LEFT JOIN pending p ON p.path=d.path WHERE (SELECT profile FROM search_state)=?", x.m.profile)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var p, r string
		if e = rows.Scan(&p, &r); e != nil {
			return nil, e
		}
		out[p] = r
	}
	return out, rows.Err()
}

// 查询只需轻量的状态信息，完整的缺失和孤立块检查留给索引诊断。
func (x *Index) QueryStatus(ctx context.Context) (map[string]any, error) {
	var pending int
	var rebuild bool
	err := x.db.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM pending), dim>0 AND profile<>? FROM search_state WHERE id=1", x.m.profile).Scan(&pending, &rebuild)
	return map[string]any{"pending": pending, "rebuild": rebuild}, err
}
func (x *Index) Inspect(ctx context.Context) (map[string]any, error) {
	tx, e := x.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	s, e := getState(ctx, tx)
	if e != nil {
		return nil, e
	}
	var docs, n, missing, extra int
	if e = tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM docs), count(*) FROM chunks`).Scan(&docs, &n); e != nil {
		return nil, e
	}
	if s.Dim > 0 {
		if e = tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM chunks WHERE id NOT IN (SELECT rowid FROM lex) OR id NOT IN (SELECT rowid FROM ann)), (SELECT count(*) FROM lex WHERE rowid NOT IN (SELECT id FROM chunks))+(SELECT count(*) FROM ann WHERE rowid NOT IN (SELECT id FROM chunks))`).Scan(&missing, &extra); e != nil {
			return nil, e
		}
	}
	var rollback bool
	if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM previous_model)").Scan(&rollback); e != nil {
		return nil, e
	}
	var pending int
	if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM pending").Scan(&pending); e != nil {
		return nil, e
	}
	return map[string]any{"documents": docs, "chunks": n, "dimension": s.Dim, "model": x.m.name, "provider": x.m.provider, "missing": missing, "orphans": extra, "rebuild": s.Dim > 0 && s.Profile != x.m.profile, "rollback": rollback, "watermark": s.Watermark, "pending": pending, "queries": x.queries.Load(), "queryErrors": x.failed.Load(), "totalQueryMicros": x.micros.Load(),
		"embeddingRequests": x.embeddingRequests.Load(), "embeddingErrors": x.embeddingErrors.Load(),
		"totalEmbeddingMicros": x.embeddingMicros.Load(), "totalRecallMicros": x.recallMicros.Load()}, nil
}
func remove(ctx context.Context, tx *sql.Tx, p string) error {
	for _, stmt := range []string{"DELETE FROM ann WHERE rowid IN (SELECT id FROM chunks WHERE path=?)", "DELETE FROM lex WHERE rowid IN (SELECT id FROM chunks WHERE path=?)", "DELETE FROM docs WHERE path=?", "DELETE FROM pending WHERE path=?"} {
		if _, err := tx.ExecContext(ctx, stmt, p); err != nil {
			return err
		}
	}
	return nil
}
func (x *Index) Remove(ctx context.Context, path string) error {
	if err := x.mu.Acquire(ctx, 1); err != nil {
		return err
	}
	defer x.mu.Release(1)
	tx, e := x.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	s, e := getState(ctx, tx)
	if e != nil || s.Dim == 0 {
		return e
	}
	if e = remove(ctx, tx, path); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "UPDATE search_state SET watermark=watermark+1"); e != nil {
		return e
	}
	return tx.Commit()
}
func (x *Index) Upsert(ctx context.Context, d Document) error {
	return x.replace(ctx, []Document{d}, false)
}
func (x *Index) Rebuild(ctx context.Context, docs []Document) error {
	return x.replace(ctx, docs, true)
}

type prepared struct {
	Document
	chunks []chunk
}

// Network requests must finish before the publish transaction. The watermark
// prevents a slower rebuild from replacing another process's new document.
func (x *Index) replace(ctx context.Context, docs []Document, rebuild bool) error {
	if err := x.mu.Acquire(ctx, 1); err != nil {
		return err
	}
	defer x.mu.Release(1)
	s, err := getState(ctx, x.db)
	if err != nil {
		return err
	}
	if !rebuild && s.Profile == x.m.profile && s.Dim > 0 {
		d := docs[0]
		if d.Revision == "" {
			return errors.New("文档版本为空")
		}
		tx, e := x.db.BeginTx(ctx, nil)
		if e != nil {
			return e
		}
		defer tx.Rollback()
		r, e := tx.ExecContext(ctx, "INSERT OR REPLACE INTO pending SELECT path,? FROM docs WHERE path=? AND revision<>?", d.Revision, d.Path, d.Revision)
		if e != nil {
			return e
		}
		if n, _ := r.RowsAffected(); n > 0 {
			r, e = tx.ExecContext(ctx, "UPDATE search_state SET watermark=watermark+1 WHERE watermark=?", s.Watermark)
			if e != nil {
				return e
			}
			if n, _ := r.RowsAffected(); n != 1 {
				return ErrChanged
			}
			s.Watermark++
		}
		if e = tx.Commit(); e != nil {
			return e
		}
	}
	return x.publish(ctx, docs, rebuild, s, nil)
}

func (x *Index) publish(ctx context.Context, docs []Document, rebuild bool, s state, verify func() error) error {
	var err error
	dim := s.Dim
	if rebuild || s.Profile != x.m.profile {
		dim = 0
	}
	if !rebuild && s.Dim > 0 && s.Profile != x.m.profile {
		return ErrProfile
	}
	var batch []prepared
	for _, d := range docs {
		if err = ctx.Err(); err != nil {
			return err
		}
		chunks, e := split(d)
		if e != nil {
			return e
		}
		if x.m.budget.file != "" {
			chunks, e = x.m.budget.split(ctx, chunks)
			if e != nil {
				return e
			}
		}
		if e = x.embedChunks(ctx, chunks, &dim, s.Dim > 0 && s.Profile == x.m.profile, rebuild); e != nil {
			return e
		}
		batch = append(batch, prepared{d, chunks})
		progress.Report(ctx, progress.Event{Stage: "索引", Done: len(batch), Total: len(docs)})
	}
	if verify != nil {
		if err = verify(); err != nil {
			return err
		}
	}
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, e := tx.ExecContext(ctx, "UPDATE search_state SET profile=?,dim=?,watermark=watermark+1 WHERE watermark=?", x.m.profile, dim, s.Watermark)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return ErrChanged
	}
	if rebuild {
		if err = backup(ctx, tx, s); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DROP TABLE IF EXISTS ann;DELETE FROM lex;DELETE FROM docs;DELETE FROM pending;"); err != nil {
			return err
		}
	}
	if dim > 0 && (s.Dim == 0 || rebuild) {
		if _, err = tx.ExecContext(ctx, fmt.Sprintf("CREATE VIRTUAL TABLE ann USING vec0(embedding float[%d] distance_metric=cosine)", dim)); err != nil {
			return err
		}
	}
	for _, b := range batch {
		if !rebuild && s.Dim > 0 {
			if e = remove(ctx, tx, b.Path); e != nil {
				return e
			}
		}
		if e = insert(ctx, tx, b); e != nil {
			return e
		}
	}
	if rebuild {
		if err = verifyPublished(ctx, tx, batch, dim); err != nil {
			return err
		}
		if _, e = tx.ExecContext(ctx, "DELETE FROM build_cache"); e != nil {
			return e
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return tx.Commit()
}
func validCached(v []byte, dim int) bool {
	if len(v) == 0 || len(v)%4 != 0 || len(v) > 8192*4 || (dim != 0 && len(v) != dim*4) {
		return false
	}
	var norm float64
	for i := 0; i < len(v); i += 4 {
		f := float64(math.Float32frombits(binary.NativeEndian.Uint32(v[i:])))
		norm += f * f
	}
	return math.Abs(norm-1) < 0.001
}

func (x *Index) embedChunks(ctx context.Context, chunks []chunk, dim *int, cache, rebuild bool) error {
	for len(chunks) > 0 {
		n := min(8, len(chunks))
		group := chunks[:n]
		chunks = chunks[n:]
		inputs := []string{}
		var misses []int
		for i, c := range group {
			if (cache || rebuild) && (x.m.provider != "local" || x.m.pkg != "") {
				sum := sha256.Sum256([]byte(c.input))
				var row *sql.Row
				if rebuild {
					row = x.db.QueryRowContext(ctx, "SELECT embedding FROM build_cache WHERE profile=? AND input_hash=?", x.m.profile, sum[:])
				} else {
					row = x.db.QueryRowContext(ctx, "SELECT embedding FROM ann WHERE rowid=(SELECT id FROM chunks WHERE input_hash=? LIMIT 1)", sum[:])
				}
				err := row.Scan(&group[i].vector)
				if err == nil && validCached(group[i].vector, *dim) {
					*dim = len(group[i].vector) / 4
					continue
				}
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			inputs = append(inputs, c.input)
			misses = append(misses, i)
		}
		progress.Report(ctx, progress.Event{Stage: "向量化", Cached: len(group) - len(misses), Calls: len(inputs)})
		v, err := x.m.embed(ctx, inputs)
		if err != nil {
			return err
		}
		if len(v) != len(misses) {
			return errors.New("嵌入响应数量不符")
		}
		for j, k := range misses {
			blob, e := encode(v[j], *dim)
			if e != nil {
				return e
			}
			*dim = len(v[j])
			group[k].vector = blob
		}
		if rebuild && len(misses) > 0 {
			tx, e := x.db.BeginTx(ctx, nil)
			if e != nil {
				return e
			}
			for _, k := range misses {
				sum := sha256.Sum256([]byte(group[k].input))
				if _, e = tx.ExecContext(ctx, "INSERT OR REPLACE INTO build_cache VALUES(?,?,?)", x.m.profile, sum[:], group[k].vector); e != nil {
					tx.Rollback()
					return e
				}
			}
			if e = tx.Commit(); e != nil {
				return e
			}
		}
	}
	return nil
}
func insert(ctx context.Context, tx *sql.Tx, b prepared) error {
	tags, _ := json.Marshal(b.Tags)
	if _, e := tx.ExecContext(ctx, "INSERT INTO docs VALUES(?,?,?,?)", b.Path, b.Revision, b.Title, string(tags)); e != nil {
		return e
	}
	title, labels := tokens(b.Title), tokens(strings.Join(b.Tags, " "))
	ids := make([]int64, 0, len(b.chunks))
	for _, c := range b.chunks {
		sum := sha256.Sum256([]byte(c.input))
		r, e := tx.ExecContext(ctx, "INSERT INTO chunks VALUES(NULL,?,?,?,?,?,?,?,?,?,?)", c.Path, c.Heading, c.Page, c.Sheet, c.Snippet, c.StartLine, c.EndLine, c.Start, c.End, sum[:])
		if e != nil {
			return e
		}
		id, e := r.LastInsertId()
		if e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO lex(rowid,title,heading,tags,body)VALUES(?,?,?,?,?)", id, title, tokens(c.Heading), labels, tokens(c.Snippet)); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO ann(rowid,embedding)VALUES(?,?)", id, c.vector); e != nil {
			return e
		}
		ids = append(ids, id)
	}
	return attachSources(ctx, tx, b, ids)
}
