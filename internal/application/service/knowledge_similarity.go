package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/somnifex/wekbgo/internal/application/service/retriever"
	app "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/searchutil"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
	"time"
)

const localFile = `type='file' AND NOT version_stage AND coalesce(metadata->>'datasource_id','')=''`
const localDocument = localFile + ` AND parse_status='completed'`

func loadUpdateFile(db *gorm.DB, kb, id string) (*types.Knowledge, error) {
	var k types.Knowledge
	err := db.Where("knowledge_base_id=? AND id=?", kb, id).Where(localDocument).Take(&k).Error
	return &k, err
}

func documentRevision(db *gorm.DB, k *types.Knowledge) (string, error) {
	if db.Dialector.Name() == "sqlite" {
		var chunks []struct {
			ID              string
			ContentRevision int
			IsEnabled       bool
			UpdatedAt       time.Time
		}
		if err := db.Model(&types.Chunk{}).Select("id,content_revision,is_enabled,updated_at").Where("knowledge_id=? AND knowledge_base_id=?", k.ID, k.KnowledgeBaseID).Order("id").Find(&chunks).Error; err != nil {
			return "", err
		}
		h := sha256.New()
		fmt.Fprintf(h, "%q/%q", k.FileHash, k.FilePath)
		for _, c := range chunks {
			fmt.Fprintf(h, "/%q:%d:%t:%s", c.ID, c.ContentRevision, c.IsEnabled, c.UpdatedAt.UTC().Format(time.RFC3339Nano))
		}
		return fmt.Sprintf("%x", h.Sum(nil)), nil
	}
	var revision string
	err := db.Raw(`SELECT md5(? || coalesce(string_agg(id||':'||content_revision||':'||is_enabled||':'||extract(epoch FROM updated_at)::text,',' ORDER BY id),'')) FROM chunks WHERE knowledge_id=? AND knowledge_base_id=? AND deleted_at IS NULL`, k.FileHash+"/"+k.FilePath, k.ID, k.KnowledgeBaseID).Scan(&revision).Error
	return revision, err
}

type documentText struct {
	ID, Hash, Revision, Text string
	Edited                   bool
	Segments                 []string
	ChunkNumbers             []int
}

func digestText(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func documentBody(chunks []types.Chunk) documentText {
	var d documentText
	var body strings.Builder
	var prev []rune
	end := 0
	seen := map[string]bool{}
	for _, c := range chunks {
		if c.ContentRevision > 0 {
			d.Edited = true
		}
		r := []rune(c.Content)
		if c.ChunkType == types.ChunkTypeText {
			// 仅在原文确实相同的情况下移除切分重叠，避免吞掉人工修订。
			overlap := end - c.StartAt
			if overlap > 0 && overlap <= len(prev) && overlap <= len(r) && slices.Equal(prev[len(prev)-overlap:], r[:overlap]) {
				r = r[overlap:]
			}
			prev = []rune(c.Content)
			end = c.EndAt
		}
		text := strings.TrimSpace(string(r))
		if text == "" {
			continue
		}
		body.WriteString(text)
		body.WriteByte('\n')
		if len(r) >= 24 && !seen[text] {
			d.Segments = append(d.Segments, text)
			d.ChunkNumbers = append(d.ChunkNumbers, c.ChunkIndex+1)
			seen[text] = true
		}
	}
	d.Text = strings.TrimSpace(body.String())
	norm := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '\ufeff' {
			return -1
		}
		return r
	}, d.Text)
	if norm != "" {
		d.Hash = digestText(norm)
	}
	return d
}

func readDocument(db *gorm.DB, k *types.Knowledge) (documentText, error) {
	rev, err := documentRevision(db, k)
	if err != nil {
		return documentText{}, err
	}
	var rows []types.Chunk
	err = db.Select("content,content_revision,chunk_type,chunk_index,start_at,end_at").Where("knowledge_base_id=? AND knowledge_id=? AND chunk_type IN ('text','image_ocr')", k.KnowledgeBaseID, k.ID).Order("chunk_index,start_at,id").Find(&rows).Error
	d := documentBody(rows)
	d.ID = k.ID
	d.Revision = rev
	return d, err
}

// 取最小的 128 个不同字符片段哈希作召回。精排使用完整片段集合。
func shingles(text string) []int32 {
	r := []rune(strings.Map(func(c rune) rune {
		if unicode.IsSpace(c) {
			return -1
		}
		return unicode.ToLower(c)
	}, text))
	if len(r) < 5 {
		return []int32{}
	}
	keys := make([]int32, 0, len(r))
	for i := 4; i < len(r); i++ {
		keys = append(keys, int32(crc32.ChecksumIEEE([]byte(string(r[i-4:i+1])))))
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func textSimilarity(a, b []int32) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	n := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i] < b[j]:
			i++
		case a[i] > b[j]:
			j++
		default:
			n++
			i++
			j++
		}
	}
	return 100 * float64(n) / float64(len(a)+len(b)-n)
}

func indexDocument(db *gorm.DB, k *types.Knowledge, d documentText, keys []int32) error {
	sig := append([]int32{}, keys[:min(128, len(keys))]...)
	return db.Exec(`INSERT INTO knowledge_document_features(knowledge_id,knowledge_base_id,revision,content_hash,signature) VALUES (?,?,?,?,?) ON CONFLICT(knowledge_id) DO UPDATE SET knowledge_base_id=excluded.knowledge_base_id,revision=excluded.revision,content_hash=excluded.content_hash,signature=excluded.signature,updated_at=CURRENT_TIMESTAMP`, k.ID, k.KnowledgeBaseID, d.Revision, d.Hash, documentArray(db, sig)).Error
}

const semanticSampleLimit = 24

func sampleIndex(i, count int) int {
	if count <= semanticSampleLimit {
		return i
	}
	return i * (count - 1) / (semanticSampleLimit - 1)
}

func samples(parts []string) []string {
	out := make([]string, min(len(parts), semanticSampleLimit))
	for i := range out {
		out[i] = parts[sampleIndex(i, len(parts))]
	}
	return out
}

func cosine(a, b []float32) float64 {
	if len(a) != len(b) {
		return 0
	}
	var x, y, z float64
	for i, v := range a {
		p, q := float64(v), float64(b[i])
		x += p * p
		y += q * q
		z += p * q
	}
	if x*y == 0 {
		return 0
	}
	return z / math.Sqrt(x*y)
}

// 仅保存去重后的片段下标和分数。正文从校验过修订号的文档读取。
type blockPair struct {
	Source int     `json:"source"`
	Target int     `json:"target"`
	Score  float64 `json:"score"`
}

type semanticMatch struct {
	Source, Target float64
	Pairs          []blockPair
}

func coverage(parts []string, matched []bool) float64 {
	var covered, total int
	for i, text := range parts {
		weight := len([]rune(text))
		total += weight
		if matched[i] {
			covered += weight
		}
	}
	if total == 0 {
		return 0
	}
	return 100 * float64(covered) / float64(total)
}

// 双向覆盖率计入所有命中。界面按来源顺序为每个命中块展示最相近的目标块。
func matchBlocks(src, dst documentText, a, b [][]float32) semanticMatch {
	left, right := make([]bool, len(a)), make([]bool, len(b))
	var result semanticMatch
	for i, v := range a {
		best := blockPair{Source: sampleIndex(i, len(src.Segments))}
		for j, w := range b {
			score := cosine(v, w)
			if score < 0.88 || math.IsNaN(score) {
				continue
			}
			left[i], right[j] = true, true
			if score*100 > best.Score {
				best.Target = sampleIndex(j, len(dst.Segments))
				best.Score = min(100, score*100)
			}
		}
		if left[i] {
			result.Pairs = append(result.Pairs, best)
		}
	}
	result.Source = coverage(samples(src.Segments), left)
	result.Target = coverage(samples(dst.Segments), right)
	return result
}

type updateMatch struct {
	ID, Revision string
	Score        float64
	*semanticMatch
	Exact bool
}

func (s *knowledgeService) semanticCandidates(ctx context.Context, k *types.Knowledge, d documentText, threshold int) ([]string, func(documentText) *semanticMatch) {
	kb, e := s.kbService.GetKnowledgeBaseByID(ctx, k.KnowledgeBaseID)
	if e != nil || !kb.IsVectorEnabled() || len(d.Segments) == 0 {
		return nil, nil
	}
	model, e := s.modelService.GetEmbeddingModel(ctx, kb.EmbeddingModelID)
	if e != nil {
		return nil, nil
	}
	engine, e := retriever.CreateRetrieveEngineForKB(ctx, s.retrieveEngine, s.ownership, kb.VectorStoreID)
	if e != nil {
		return nil, nil
	}
	parts := samples(d.Segments)
	vectors, e := model.BatchEmbedWithPool(ctx, model, parts)
	if e != nil || len(vectors) != len(parts) {
		return nil, nil
	}
	votes := map[string]int{}
	var ids []string
	for i := 0; i < len(parts); i += (len(parts) + 5) / 6 {
		results, err := engine.Retrieve(ctx, []types.RetrieveParams{{Query: parts[i], Embedding: vectors[i], KnowledgeBaseIDs: []string{kb.ID}, ExcludeKnowledgeIDs: []string{k.ID}, TopK: 12, Threshold: min(0.8, float64(threshold)/100), RetrieverType: types.VectorRetrieverType}})
		if err != nil {
			return nil, nil
		}
		seen := map[string]bool{}
		for _, r := range results {
			for _, hit := range r.Results {
				if hit.KnowledgeID == k.ID || seen[hit.KnowledgeID] {
					continue
				}
				seen[hit.KnowledgeID] = true
				if votes[hit.KnowledgeID] == 0 {
					ids = append(ids, hit.KnowledgeID)
				}
				votes[hit.KnowledgeID]++
			}
		}
	}
	slices.SortStableFunc(ids, func(a, b string) int { return votes[b] - votes[a] })
	return ids[:min(5, len(ids))], func(other documentText) *semanticMatch {
		b := samples(other.Segments)
		if len(b) == 0 {
			return nil
		}
		v, err := model.BatchEmbedWithPool(ctx, model, b)
		if err != nil || len(v) != len(b) {
			return nil
		}
		result := matchBlocks(d, other, vectors, v)
		return &result
	}
}

func (s *knowledgeService) detectFile(ctx context.Context, j detectionTask) error {
	db := s.db.WithContext(ctx)
	k, err := loadUpdateFile(db, j.KnowledgeBaseID, j.KnowledgeID)
	if err != nil {
		return err
	}
	d, err := readDocument(db, k)
	if err != nil {
		return err
	}
	more, err := fillDocumentFeatures(db, k, d)
	if err != nil {
		return err
	}
	if more {
		return db.Model(&detectionTask{}).Where("id=? AND attempt=? AND status='running'", j.ID, j.Attempt).Updates(map[string]any{"status": "waiting", "next_run_at": gorm.Expr("CURRENT_TIMESTAMP")}).Error
	}
	keys := shingles(d.Text)
	var ids []string
	base := func() *gorm.DB {
		return db.Table("knowledge_document_features").Where("knowledge_base_id=? AND knowledge_id<>?", j.KnowledgeBaseID, k.ID)
	}
	if d.Hash != "" {
		if err = base().Where("content_hash<>'' AND content_hash=?", d.Hash).Limit(10).Pluck("knowledge_id", &ids).Error; err != nil {
			return err
		}
	}
	var compare func(documentText) *semanticMatch
	if j.Mode != "off" && len(keys) > 0 {
		names, similar, err := documentCandidates(db, k, keys[:min(128, len(keys))])
		if err != nil {
			return err
		}
		if j.Mode == "deep" {
			var semantic []string
			semantic, compare = s.semanticCandidates(ctx, k, d, j.Threshold)
			ids = append(ids, semantic...)
		}
		ids = append(append(ids, names...), similar...)
	}
	if j.Mode == "deep" && compare == nil {
		j.Warning = "text_only"
	}
	var candidates []types.Knowledge
	if len(ids) > 0 {
		if err = db.Where(localDocument).Where("knowledge_base_id=? AND id IN ? AND id<>?", j.KnowledgeBaseID, ids, k.ID).Find(&candidates).Error; err != nil {
			return err
		}
	}
	slices.SortFunc(candidates, func(a, b types.Knowledge) int { return slices.Index(ids, a.ID) - slices.Index(ids, b.ID) })
	var matches []updateMatch
	for i := range candidates {
		other, e := readDocument(db, &candidates[i])
		if e != nil {
			return e
		}
		m := updateMatch{ID: other.ID, Revision: other.Revision, Exact: d.Hash != "" && other.Hash == d.Hash}
		if m.Exact {
			m.Score = 100
		} else if j.Mode != "off" {
			m.Score = textSimilarity(keys, shingles(other.Text))
			if compare != nil && i < 5 {
				m.semanticMatch = compare(other)
				if m.semanticMatch == nil {
					j.Warning = "partial_semantic"
				} else if m.Source*m.Target > 0 {
					m.Score = max(m.Score, 2*m.Source*m.Target/(m.Source+m.Target))
				}
			}
		}
		if m.Score >= float64(j.Threshold) {
			matches = append(matches, m)
		}
	}
	return db.Transaction(func(tx *gorm.DB) error { return saveMatches(tx, j, d, matches) })
}

func checkCandidateRevision(tx *gorm.DB, kb, id, revision string) error {
	candidate, err := loadUpdateFile(tx, kb, id)
	if err != nil {
		return err
	}
	actual, err := documentRevision(tx, candidate)
	if err != nil {
		return err
	}
	if actual != revision {
		return app.NewConflictError("candidate changed")
	}
	return nil
}

func saveMatches(tx *gorm.DB, j detectionTask, d documentText, matches []updateMatch) error {
	if err := lockDetection(tx, j); err != nil {
		return err
	}
	if err := lockDocument(tx, j.KnowledgeBaseID); err != nil {
		return err
	}
	k, e := loadUpdateFile(tx, j.KnowledgeBaseID, d.ID)
	if e != nil {
		return e
	}
	rev, e := documentRevision(tx, k)
	if e != nil {
		return e
	}
	if rev != d.Revision {
		return app.NewConflictError("document changed")
	}
	// An upload's exact-only check can finish after an explicit similarity scan.
	// Keep the review for this revision, including its original selection token.
	if j.Mode == "off" {
		var pending bool
		if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM knowledge_update_items i
 JOIN knowledge_detection_tasks t ON t.id=i.task_id
 WHERE i.knowledge_base_id=? AND i.knowledge_id=? AND i.source_revision=?
 AND i.status='pending' AND i.match_type<>'file' AND t.mode IN ('quick','deep'))`, j.KnowledgeBaseID, d.ID, rev).Scan(&pending).Error; err != nil {
			return err
		}
		if pending {
			return finishDetection(tx, j)
		}
	}
	if err := tx.Exec(`UPDATE knowledge_update_items SET status='superseded',revision=revision+1,processed_at=CURRENT_TIMESTAMP WHERE knowledge_id=? AND knowledge_base_id=? AND match_type<>'file' AND status='pending'`, d.ID, j.KnowledgeBaseID).Error; err != nil {
		return err
	}
	item := uuid.NewString()
	created := false
	slices.SortStableFunc(matches, func(a, b updateMatch) int {
		if a.Exact && !b.Exact {
			return -1
		}
		if b.Exact && !a.Exact {
			return 1
		}
		return 0
	})
	for _, m := range matches {
		if err := checkCandidateRevision(tx, j.KnowledgeBaseID, m.ID, m.Revision); err != nil {
			return err
		}
		pair := []string{d.ID + d.Revision, m.ID + m.Revision}
		slices.Sort(pair)
		key := digestText(strings.Join(pair, "/"))
		var skip bool
		if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM knowledge_update_candidates c JOIN knowledge_update_items i ON i.id=c.item_id WHERE c.pair_key=? AND i.knowledge_base_id=? AND (c.dismissed OR i.status='pending'))`, key, j.KnowledgeBaseID).Scan(&skip).Error; err != nil {
			return err
		}
		if skip {
			continue
		}
		if !created {
			kind := "similar"
			if m.Exact {
				kind = "text"
			}
			if err := tx.Exec("INSERT INTO knowledge_update_items(id,task_id,knowledge_base_id,knowledge_id,source_revision,match_type) VALUES(?,?,?,?,?,?)", item, j.ID, j.KnowledgeBaseID, d.ID, d.Revision, kind).Error; err != nil {
				return err
			}
			created = true
		}
		var source, target *float64
		var pairs *string
		if m.semanticMatch != nil {
			source, target = &m.Source, &m.Target
			if len(m.Pairs) > 0 {
				encoded, err := json.Marshal(m.Pairs)
				if err != nil {
					return err
				}
				value := string(encoded)
				pairs = &value
			}
		}
		if err := tx.Exec(`INSERT INTO knowledge_update_candidates
            (item_id,knowledge_id,revision,similarity,source_coverage,target_coverage,pair_key,block_pairs)
            VALUES(?,?,?,?,?,?,?,?)`, item, m.ID, m.Revision, m.Score, source, target, key, pairs).Error; err != nil {
			return err
		}
	}
	return finishDetection(tx, j)
}

func finishDetection(tx *gorm.DB, j detectionTask) error {
	return tx.Model(&detectionTask{}).Where("id=?", j.ID).Updates(map[string]any{"status": "completed", "error_message": j.Warning, "updated_at": gorm.Expr("CURRENT_TIMESTAMP")}).Error
}

// 只在计算本批正文时持锁。进程中断由事务回滚自动释放，其他检测任务等待整库补齐后再召回。
func fillDocumentFeatures(db *gorm.DB, k *types.Knowledge, d documentText) (bool, error) {
	if db.Dialector.Name() == "sqlite" {
		return fillSQLiteFeatures(db, k, d)
	}
	var more bool
	err := db.Transaction(func(tx *gorm.DB) error {
		var locked bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(hashtextextended(?,1))", k.KnowledgeBaseID).Scan(&locked).Error; err != nil {
			return err
		}
		if !locked {
			more = true
			return nil
		}
		// 兼容缺失的旧特征行和未触发分块更新的修订。
		if err := tx.Exec(`INSERT INTO knowledge_document_features(knowledge_id,knowledge_base_id,revision,content_hash,signature)
		 VALUES (?,?,'','','{}') ON CONFLICT(knowledge_id) DO UPDATE SET revision='',content_hash='',signature='{}'
		 WHERE knowledge_document_features.revision NOT IN ('',?)`, k.ID, k.KnowledgeBaseID, d.Revision).Error; err != nil {
			return err
		}
		var ids []string
		if err := tx.Raw(`SELECT knowledge_id FROM knowledge_document_features WHERE knowledge_base_id=? AND revision='' ORDER BY knowledge_id LIMIT 32 FOR UPDATE SKIP LOCKED`, k.KnowledgeBaseID).Scan(&ids).Error; err != nil {
			return err
		}
		for _, id := range ids {
			doc, err := loadUpdateFile(tx, k.KnowledgeBaseID, id)
			if err != nil {
				return err
			}
			body := d
			if id != d.ID {
				body, err = readDocument(tx, doc)
				if err != nil {
					return err
				}
			}
			if err := checkCandidateRevision(tx, k.KnowledgeBaseID, id, body.Revision); err != nil {
				return err
			}
			if err := indexDocument(tx, doc, body, shingles(body.Text)); err != nil {
				return err
			}
		}
		return tx.Raw("SELECT EXISTS(SELECT 1 FROM knowledge_document_features WHERE knowledge_base_id=? AND revision='')", k.KnowledgeBaseID).Scan(&more).Error
	})
	return more, err
}

func documentCandidates(db *gorm.DB, k *types.Knowledge, keys []int32) (names, similar []string, err error) {
	if db.Dialector.Name() != "sqlite" {
		if err = db.Model(&types.Knowledge{}).Where(localDocument).Where("knowledge_base_id=? AND id<>? AND lower(file_name) % lower(?)", k.KnowledgeBaseID, k.ID, k.FileName).Order("updated_at DESC").Limit(5).Pluck("id", &names).Error; err != nil {
			return nil, nil, err
		}
		sig := pq.Array(keys)
		if err = db.Raw(`SELECT knowledge_id FROM knowledge_document_features
 WHERE knowledge_base_id=? AND knowledge_id<>? AND signature && ?::integer[]
 ORDER BY cardinality(ARRAY(SELECT unnest(signature) INTERSECT SELECT unnest(?::integer[]))) DESC, knowledge_id LIMIT 12`, k.KnowledgeBaseID, k.ID, sig, sig).Scan(&similar).Error; err != nil {
			return nil, nil, err
		}

		return names, similar, nil
	}
	grams := searchutil.TitleTrigrams(k.FileName)
	for offset := 0; len(grams) > 0 && len(names) < 5; offset += 128 {
		var files []struct{ ID, FileName string }
		if err = db.Model(&types.Knowledge{}).Select("id,file_name").Where(localDocument).Where("knowledge_base_id=? AND id<>?", k.KnowledgeBaseID, k.ID).Order("updated_at DESC,id").Limit(128).Offset(offset).Find(&files).Error; err != nil {
			return nil, nil, err
		}
		for _, f := range files {
			if searchutil.TrigramJaccard(grams, searchutil.TitleTrigrams(f.FileName)) >= 0.3 {
				names = append(names, f.ID)
				if len(names) == 5 {
					break
				}
			}
		}
		if len(files) < 128 {
			break
		}
	}
	err = db.Raw(`SELECT f.knowledge_id FROM knowledge_document_features f,json_each(f.signature) s
 WHERE f.knowledge_base_id=? AND f.knowledge_id<>? AND s.value IN (SELECT value FROM json_each(?))
 GROUP BY f.knowledge_id ORDER BY count(DISTINCT s.value) DESC,f.knowledge_id LIMIT 12`, k.KnowledgeBaseID, k.ID, documentArray(db, keys)).Scan(&similar).Error
	return names, similar, err
}

// Compute shingles before taking the single SQLite writer, then verify the
// revision again in the same transaction as the upsert.
func fillSQLiteFeatures(db *gorm.DB, k *types.Knowledge, d documentText) (bool, error) {
	var ids []string
	if err := db.Raw(`SELECT knowledge_id FROM knowledge_document_features WHERE knowledge_base_id=? AND revision='' AND knowledge_id<>? ORDER BY knowledge_id LIMIT 31`, k.KnowledgeBaseID, k.ID).Scan(&ids).Error; err != nil {
		return false, err
	}
	for _, id := range append(ids, k.ID) {
		doc, body := k, d
		if id != k.ID {
			var err error
			doc, err = loadUpdateFile(db, k.KnowledgeBaseID, id)
			if err != nil {
				return false, err
			}
			body, err = readDocument(db, doc)
			if err != nil {
				return false, err
			}
		}
		keys := shingles(body.Text)
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := checkCandidateRevision(tx, k.KnowledgeBaseID, id, body.Revision); err != nil {
				return err
			}
			return indexDocument(tx, doc, body, keys)
		}); err != nil {
			return false, err
		}
	}
	var more bool
	err := db.Raw("SELECT EXISTS(SELECT 1 FROM knowledge_document_features WHERE knowledge_base_id=? AND revision='')", k.KnowledgeBaseID).Scan(&more).Error
	return more, err
}
