ALTER TABLE task_pending_ops ADD COLUMN IF NOT EXISTS claim_epoch BIGINT NOT NULL DEFAULT 0;
ALTER TABLE wiki_pages ADD COLUMN IF NOT EXISTS contribution_version BIGINT NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_wiki_pages_folder ON wiki_pages(knowledge_base_id,folder_id);
CREATE INDEX IF NOT EXISTS idx_wiki_pages_source_refs_trgm ON wiki_pages USING gin ((source_refs::text) gin_trgm_ops);
DO $$ BEGIN
  IF EXISTS (SELECT FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='task_pending_ops' AND column_name='dedup_key' AND data_type='character varying') THEN
    ALTER TABLE task_pending_ops ALTER COLUMN dedup_key TYPE TEXT;
  END IF;
END $$;
CREATE TABLE IF NOT EXISTS wiki_page_contributions (
  page_id TEXT NOT NULL REFERENCES wiki_pages(id) ON DELETE CASCADE,
  knowledge_base_id TEXT NOT NULL,
  knowledge_id TEXT NOT NULL,
  source_revision TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  content TEXT NOT NULL,
  chunk_refs TEXT NOT NULL DEFAULT '[]',
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (page_id, knowledge_id)
);
CREATE INDEX IF NOT EXISTS idx_wiki_contribution_source ON wiki_page_contributions(knowledge_base_id,knowledge_id);
CREATE TABLE IF NOT EXISTS wiki_ingest_plans (
  pending_op_id BIGINT PRIMARY KEY REFERENCES task_pending_ops(id) ON DELETE CASCADE,
  knowledge_base_id TEXT NOT NULL,
  knowledge_id TEXT NOT NULL,
  source_attempt INTEGER NOT NULL,
  source_revision TEXT NOT NULL,
  format_version INTEGER NOT NULL DEFAULT 1,
  attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 3),
  lock_waits INTEGER NOT NULL DEFAULT 0 CHECK (lock_waits BETWEEN 0 AND 18),
  language TEXT NOT NULL DEFAULT '',
  payload TEXT NOT NULL DEFAULT '',
  model_calls INTEGER NOT NULL DEFAULT 0,
  reported_calls INTEGER NOT NULL DEFAULT 0,
  tokens BIGINT NOT NULL DEFAULT 0,
  updated_at TIMESTAMPTZ NOT NULL
);
CREATE TABLE IF NOT EXISTS wiki_ingest_page_progress (
  pending_op_id BIGINT NOT NULL REFERENCES wiki_ingest_plans(pending_op_id) ON DELETE CASCADE,
  slug TEXT NOT NULL,
  page_id TEXT NOT NULL DEFAULT '',
  version INTEGER NOT NULL DEFAULT 0,
  contribution_version BIGINT NOT NULL DEFAULT 0,
  attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 3),
  correction BOOLEAN NOT NULL DEFAULT FALSE,
  applied BOOLEAN NOT NULL DEFAULT FALSE,
  effects_done BOOLEAN NOT NULL DEFAULT FALSE CHECK (NOT effects_done OR applied),
  handed_off BOOLEAN NOT NULL DEFAULT FALSE CHECK (NOT handed_off OR effects_done),
  PRIMARY KEY (pending_op_id, slug)
);
CREATE TABLE IF NOT EXISTS wiki_ingest_map_steps (
  pending_op_id BIGINT NOT NULL REFERENCES task_pending_ops(id) ON DELETE CASCADE,
  source_attempt INTEGER NOT NULL,
  source_revision TEXT NOT NULL,
  stage TEXT NOT NULL,
  segment INTEGER NOT NULL,
  model_id TEXT NOT NULL,
  request_digest TEXT NOT NULL,
  payload TEXT NOT NULL,
  PRIMARY KEY (pending_op_id,source_attempt,source_revision,stage,segment,model_id,request_digest)
);
CREATE TABLE IF NOT EXISTS wiki_ingest_results (
  knowledge_base_id TEXT NOT NULL,
  knowledge_id TEXT NOT NULL,
  source_attempt INTEGER NOT NULL,
  source_revision TEXT NOT NULL,
  wiki_status TEXT NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0,
  fail_count INTEGER NOT NULL DEFAULT 0,
  model_calls INTEGER NOT NULL DEFAULT 0,
  reported_calls INTEGER NOT NULL DEFAULT 0,
  tokens BIGINT NOT NULL DEFAULT 0,
  page_retries INTEGER NOT NULL DEFAULT 0,
  pages_done INTEGER NOT NULL DEFAULT 0,
  pages_total INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  snapshot TEXT NOT NULL DEFAULT '',
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (knowledge_base_id,knowledge_id,source_attempt,source_revision)
);
CREATE INDEX IF NOT EXISTS idx_wiki_results_recent ON wiki_ingest_results(knowledge_base_id,knowledge_id,updated_at DESC);
