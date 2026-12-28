package searchutil

// CurrentChunk joins the live chunk, document and knowledge base. Processing
// may continue while the previous published chunks are still searchable.
const CurrentChunk = `c.deleted_at IS NULL AND c.is_enabled AND k.deleted_at IS NULL
 AND NOT k.version_stage AND k.enable_status='enabled' AND k.parse_status NOT IN ('deleting','cancelled')
 AND kb.deleted_at IS NULL`

const CurrentChunkTables = `chunks c JOIN knowledges k ON k.id=c.knowledge_id AND k.knowledge_base_id=c.knowledge_base_id
 JOIN knowledge_bases kb ON kb.id=c.knowledge_base_id`

// LiveIndexRow is used with fixed SQL aliases only.
func LiveIndexRow(alias string) string {
	return "EXISTS (SELECT 1 FROM " + CurrentChunkTables + " WHERE " + CurrentChunk +
		" AND c.id=" + alias + ".chunk_id AND c.knowledge_id=" + alias + ".knowledge_id AND c.knowledge_base_id=" + alias + ".knowledge_base_id)"
}
