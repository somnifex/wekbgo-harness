-- Manual PostgreSQL rollback only. Stop all writers before executing.
BEGIN;
LOCK TABLE task_pending_ops IN ACCESS EXCLUSIVE MODE;
DO $$ DECLARE oversized bigint;
BEGIN
  SELECT count(*) INTO oversized FROM task_pending_ops WHERE char_length(dedup_key)>128;
  IF oversized>0 THEN
    RAISE EXCEPTION 'Drain % oversized task keys before rollback', oversized USING ERRCODE = '22001';
  END IF;
  ALTER TABLE task_pending_ops ALTER COLUMN dedup_key TYPE varchar(128);
END $$;
COMMIT;
