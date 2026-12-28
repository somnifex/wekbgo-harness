CREATE TRIGGER trg_chunk_images_insert AFTER INSERT ON chunks
BEGIN
    INSERT INTO chunk_images (chunk_id,image_index,knowledge_base_id,knowledge_id,chunk_type,
        image_key,url,original_url,caption,ocr_text,attrs,is_enabled,status,created_at,updated_at)
    SELECT NEW.id,e.key,NEW.knowledge_base_id,NEW.knowledge_id,coalesce(NEW.chunk_type,''),
        coalesce(nullif(e.value->>'url',''),nullif(e.value->>'original_url',''),NEW.id||'#'||e.key),
        coalesce(e.value->>'url',''),coalesce(e.value->>'original_url',''),coalesce(e.value->>'caption',''),
        coalesce(e.value->>'ocr_text',''),CASE WHEN json_type(e.value,'$.attrs.attrs')='object'
            THEN json_extract(e.value,'$.attrs.attrs') ELSE '{}' END,
        NEW.is_enabled,coalesce(NEW.status,0),NEW.created_at,NEW.updated_at
    FROM json_each(CASE WHEN json_valid(NEW.image_info) AND substr(ltrim(NEW.image_info),1,1)='[' THEN NEW.image_info ELSE '[]' END) e
    WHERE e.type='object' AND NEW.deleted_at IS NULL;
END;

CREATE TRIGGER trg_chunk_images_update AFTER UPDATE OF image_info,is_enabled,status,deleted_at,knowledge_base_id,knowledge_id,chunk_type,created_at,updated_at ON chunks
BEGIN
    DELETE FROM chunk_images WHERE chunk_id=OLD.id;
    INSERT INTO chunk_images (chunk_id,image_index,knowledge_base_id,knowledge_id,chunk_type,
        image_key,url,original_url,caption,ocr_text,attrs,is_enabled,status,created_at,updated_at)
    SELECT NEW.id,e.key,NEW.knowledge_base_id,NEW.knowledge_id,coalesce(NEW.chunk_type,''),
        coalesce(nullif(e.value->>'url',''),nullif(e.value->>'original_url',''),NEW.id||'#'||e.key),
        coalesce(e.value->>'url',''),coalesce(e.value->>'original_url',''),coalesce(e.value->>'caption',''),
        coalesce(e.value->>'ocr_text',''),CASE WHEN json_type(e.value,'$.attrs.attrs')='object'
            THEN json_extract(e.value,'$.attrs.attrs') ELSE '{}' END,
        NEW.is_enabled,coalesce(NEW.status,0),NEW.created_at,NEW.updated_at
    FROM json_each(CASE WHEN json_valid(NEW.image_info) AND substr(ltrim(NEW.image_info),1,1)='[' THEN NEW.image_info ELSE '[]' END) e
    WHERE e.type='object' AND NEW.deleted_at IS NULL;
END;

CREATE TRIGGER trg_chunk_images_delete AFTER DELETE ON chunks
BEGIN
    DELETE FROM chunk_images WHERE chunk_id=OLD.id;
END;

CREATE TRIGGER object_bytes_insert AFTER INSERT ON resources
WHEN CASE WHEN NEW.deleted_at IS NULL THEN max(coalesce(NEW.size,0),0) ELSE 0 END <> 0
BEGIN
    UPDATE storage_usage SET object_bytes = object_bytes + CASE WHEN NEW.deleted_at IS NULL THEN max(coalesce(NEW.size,0),0) ELSE 0 END;
    SELECT RAISE(ABORT,'Storage counter missing') WHERE changes()<>1;
    SELECT RAISE(ABORT,'Storage quota exceeded') WHERE CASE WHEN NEW.deleted_at IS NULL THEN max(coalesce(NEW.size,0),0) ELSE 0 END > 0 AND EXISTS (
        SELECT 1 FROM storage_usage,system_settings WHERE key='storage.quota_mb'
        AND CAST(value AS INTEGER)>0 AND object_bytes+index_bytes>CAST(value AS INTEGER)*1048576);
END;

CREATE TRIGGER object_bytes_update AFTER UPDATE OF size,deleted_at ON resources
WHEN CASE WHEN NEW.deleted_at IS NULL THEN max(coalesce(NEW.size,0),0) ELSE 0 END - CASE WHEN OLD.deleted_at IS NULL THEN max(coalesce(OLD.size,0),0) ELSE 0 END <> 0
BEGIN
    UPDATE storage_usage SET object_bytes = object_bytes + CASE WHEN NEW.deleted_at IS NULL THEN max(coalesce(NEW.size,0),0) ELSE 0 END - CASE WHEN OLD.deleted_at IS NULL THEN max(coalesce(OLD.size,0),0) ELSE 0 END;
    SELECT RAISE(ABORT,'Storage counter missing') WHERE changes()<>1;
    SELECT RAISE(ABORT,'Storage quota exceeded') WHERE CASE WHEN NEW.deleted_at IS NULL THEN max(coalesce(NEW.size,0),0) ELSE 0 END - CASE WHEN OLD.deleted_at IS NULL THEN max(coalesce(OLD.size,0),0) ELSE 0 END > 0 AND EXISTS (
        SELECT 1 FROM storage_usage,system_settings WHERE key='storage.quota_mb'
        AND CAST(value AS INTEGER)>0 AND object_bytes+index_bytes>CAST(value AS INTEGER)*1048576);
END;

CREATE TRIGGER object_bytes_delete AFTER DELETE ON resources
WHEN 0 - CASE WHEN OLD.deleted_at IS NULL THEN max(coalesce(OLD.size,0),0) ELSE 0 END <> 0
BEGIN
    UPDATE storage_usage SET object_bytes = object_bytes + 0 - CASE WHEN OLD.deleted_at IS NULL THEN max(coalesce(OLD.size,0),0) ELSE 0 END;
    SELECT RAISE(ABORT,'Storage counter missing') WHERE changes()<>1;
    SELECT RAISE(ABORT,'Storage quota exceeded') WHERE 0 - CASE WHEN OLD.deleted_at IS NULL THEN max(coalesce(OLD.size,0),0) ELSE 0 END > 0 AND EXISTS (
        SELECT 1 FROM storage_usage,system_settings WHERE key='storage.quota_mb'
        AND CAST(value AS INTEGER)>0 AND object_bytes+index_bytes>CAST(value AS INTEGER)*1048576);
END;

CREATE TRIGGER index_bytes_insert AFTER INSERT ON knowledges
WHEN CASE WHEN NEW.deleted_at IS NULL THEN max(coalesce(NEW.storage_size,0),0) ELSE 0 END <> 0
BEGIN
    UPDATE storage_usage SET index_bytes = index_bytes + CASE WHEN NEW.deleted_at IS NULL THEN max(coalesce(NEW.storage_size,0),0) ELSE 0 END;
    SELECT RAISE(ABORT,'Storage counter missing') WHERE changes()<>1;
    SELECT RAISE(ABORT,'Storage quota exceeded') WHERE CASE WHEN NEW.deleted_at IS NULL THEN max(coalesce(NEW.storage_size,0),0) ELSE 0 END > 0 AND EXISTS (
        SELECT 1 FROM storage_usage,system_settings WHERE key='storage.quota_mb'
        AND CAST(value AS INTEGER)>0 AND object_bytes+index_bytes>CAST(value AS INTEGER)*1048576);
END;

CREATE TRIGGER index_bytes_update AFTER UPDATE OF storage_size,deleted_at ON knowledges
WHEN CASE WHEN NEW.deleted_at IS NULL THEN max(coalesce(NEW.storage_size,0),0) ELSE 0 END - CASE WHEN OLD.deleted_at IS NULL THEN max(coalesce(OLD.storage_size,0),0) ELSE 0 END <> 0
BEGIN
    UPDATE storage_usage SET index_bytes = index_bytes + CASE WHEN NEW.deleted_at IS NULL THEN max(coalesce(NEW.storage_size,0),0) ELSE 0 END - CASE WHEN OLD.deleted_at IS NULL THEN max(coalesce(OLD.storage_size,0),0) ELSE 0 END;
    SELECT RAISE(ABORT,'Storage counter missing') WHERE changes()<>1;
    SELECT RAISE(ABORT,'Storage quota exceeded') WHERE CASE WHEN NEW.deleted_at IS NULL THEN max(coalesce(NEW.storage_size,0),0) ELSE 0 END - CASE WHEN OLD.deleted_at IS NULL THEN max(coalesce(OLD.storage_size,0),0) ELSE 0 END > 0 AND EXISTS (
        SELECT 1 FROM storage_usage,system_settings WHERE key='storage.quota_mb'
        AND CAST(value AS INTEGER)>0 AND object_bytes+index_bytes>CAST(value AS INTEGER)*1048576);
END;

CREATE TRIGGER index_bytes_delete AFTER DELETE ON knowledges
WHEN 0 - CASE WHEN OLD.deleted_at IS NULL THEN max(coalesce(OLD.storage_size,0),0) ELSE 0 END <> 0
BEGIN
    UPDATE storage_usage SET index_bytes = index_bytes + 0 - CASE WHEN OLD.deleted_at IS NULL THEN max(coalesce(OLD.storage_size,0),0) ELSE 0 END;
    SELECT RAISE(ABORT,'Storage counter missing') WHERE changes()<>1;
    SELECT RAISE(ABORT,'Storage quota exceeded') WHERE 0 - CASE WHEN OLD.deleted_at IS NULL THEN max(coalesce(OLD.storage_size,0),0) ELSE 0 END > 0 AND EXISTS (
        SELECT 1 FROM storage_usage,system_settings WHERE key='storage.quota_mb'
        AND CAST(value AS INTEGER)>0 AND object_bytes+index_bytes>CAST(value AS INTEGER)*1048576);
END;

CREATE TRIGGER kb_revoke_user AFTER UPDATE OF is_active,deleted_at ON users WHEN OLD.is_active AND OLD.deleted_at IS NULL AND (NOT NEW.is_active OR NEW.deleted_at IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT,'transfer the last knowledge base ownership first') WHERE EXISTS (
        SELECT 1 FROM kb_owners o JOIN knowledge_bases k ON k.id=o.kb_id AND k.deleted_at IS NULL
        WHERE o.user_id=OLD.id AND NOT EXISTS (
            SELECT 1 FROM kb_owners other JOIN users u ON u.id=other.user_id AND u.is_active AND u.deleted_at IS NULL
            WHERE other.kb_id=o.kb_id AND other.user_id<>OLD.id));
    UPDATE kb_permissions SET revision = revision + 1, updated_at = CURRENT_TIMESTAMP
        WHERE kb_id IN (
            SELECT kb_id FROM kb_owners WHERE user_id = OLD.id
            UNION
            SELECT kb_id FROM kb_user_grants WHERE user_id = OLD.id
        );
    DELETE FROM api_key_roles WHERE user_role_id IN
        (SELECT id FROM user_roles WHERE user_id = OLD.id);
    DELETE FROM mcp_endpoint_roles WHERE user_role_id IN
        (SELECT id FROM user_roles WHERE user_id = OLD.id);
    UPDATE user_roles SET revoked_at = CURRENT_TIMESTAMP WHERE user_id = OLD.id AND revoked_at IS NULL;
    DELETE FROM kb_user_grants WHERE user_id = OLD.id;
    DELETE FROM kb_owners WHERE user_id = OLD.id;
    UPDATE api_keys SET revoked_at = COALESCE(revoked_at, CURRENT_TIMESTAMP),
        authorization_status = 'revoked', updated_at = CURRENT_TIMESTAMP
        WHERE (holder_user_id = OLD.id OR (holder_type = 'user' AND holder_id = OLD.id)) AND scope_type = 'application';
    UPDATE mcp_endpoints SET enabled = false, authorization_status = 'revoked',
        updated_at = CURRENT_TIMESTAMP WHERE holder_user_id = OLD.id;
END;

CREATE TRIGGER kb_delete_user BEFORE DELETE ON users
BEGIN
    SELECT RAISE(ABORT,'transfer the last knowledge base ownership first') WHERE EXISTS (
        SELECT 1 FROM kb_owners o JOIN knowledge_bases k ON k.id=o.kb_id AND k.deleted_at IS NULL
        WHERE o.user_id=OLD.id AND NOT EXISTS (
            SELECT 1 FROM kb_owners other JOIN users u ON u.id=other.user_id AND u.is_active AND u.deleted_at IS NULL
            WHERE other.kb_id=o.kb_id AND other.user_id<>OLD.id));
    UPDATE kb_permissions SET revision = revision + 1, updated_at = CURRENT_TIMESTAMP
        WHERE kb_id IN (
            SELECT kb_id FROM kb_owners WHERE user_id = OLD.id
            UNION
            SELECT kb_id FROM kb_user_grants WHERE user_id = OLD.id
        );
    DELETE FROM api_key_roles WHERE user_role_id IN
        (SELECT id FROM user_roles WHERE user_id = OLD.id);
    DELETE FROM mcp_endpoint_roles WHERE user_role_id IN
        (SELECT id FROM user_roles WHERE user_id = OLD.id);
    UPDATE user_roles SET revoked_at = CURRENT_TIMESTAMP WHERE user_id = OLD.id AND revoked_at IS NULL;
    DELETE FROM kb_user_grants WHERE user_id = OLD.id;
    DELETE FROM kb_owners WHERE user_id = OLD.id;
    UPDATE api_keys SET revoked_at = COALESCE(revoked_at, CURRENT_TIMESTAMP),
        authorization_status = 'revoked', updated_at = CURRENT_TIMESTAMP
        WHERE (holder_user_id = OLD.id OR (holder_type = 'user' AND holder_id = OLD.id)) AND scope_type = 'application';
    UPDATE mcp_endpoints SET enabled = false, authorization_status = 'revoked',
        updated_at = CURRENT_TIMESTAMP WHERE holder_user_id = OLD.id;
END;

CREATE TRIGGER kb_scope_cleanup AFTER UPDATE OF deleted_at ON knowledge_bases
WHEN OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL
BEGIN
    DELETE FROM system_settings WHERE key IN (
        SELECT 'integrations.identity.'||id FROM api_keys WHERE scope_type='application' AND revoked_at IS NULL
        AND OLD.id IN (SELECT value FROM json_each(knowledge_base_ids))
        AND NOT EXISTS (SELECT 1 FROM json_each(knowledge_base_ids) WHERE value<>OLD.id)
        AND 'manage_iam' NOT IN (SELECT value FROM json_each(capabilities)));
    UPDATE api_keys SET
        revoked_at=CASE WHEN NOT EXISTS (SELECT 1 FROM json_each(knowledge_base_ids) WHERE value<>OLD.id)
            AND 'manage_iam' NOT IN (SELECT value FROM json_each(capabilities)) THEN CURRENT_TIMESTAMP ELSE revoked_at END,
        authorization_status=CASE WHEN NOT EXISTS (SELECT 1 FROM json_each(knowledge_base_ids) WHERE value<>OLD.id)
            AND 'manage_iam' NOT IN (SELECT value FROM json_each(capabilities)) THEN 'revoked' ELSE authorization_status END,
        knowledge_base_ids=(SELECT json_group_array(value) FROM json_each(knowledge_base_ids) WHERE value<>OLD.id),
        updated_at=CURRENT_TIMESTAMP WHERE scope_type='application' AND revoked_at IS NULL
        AND OLD.id IN (SELECT value FROM json_each(knowledge_base_ids));
    UPDATE mcp_endpoints SET knowledge_base_ids=(SELECT json_group_array(value) FROM json_each(knowledge_base_ids) WHERE value<>OLD.id),
        enabled=enabled AND EXISTS (SELECT 1 FROM json_each(knowledge_base_ids) WHERE value<>OLD.id), updated_at=CURRENT_TIMESTAMP
        WHERE deleted_at IS NULL AND OLD.id IN (SELECT value FROM json_each(knowledge_base_ids));
    DELETE FROM kb_role_grants WHERE kb_id=OLD.id;
    DELETE FROM kb_user_grants WHERE kb_id=OLD.id;
    DELETE FROM kb_owners WHERE kb_id=OLD.id;
    DELETE FROM role_management_scopes WHERE resource_type='knowledge_base' AND resource_id=OLD.id;
END;

CREATE TRIGGER document_features_insert AFTER INSERT ON knowledges WHEN NEW.type='file' AND NEW.parse_status='completed'
BEGIN
    DELETE FROM knowledge_document_features WHERE knowledge_id=NEW.id AND (NEW.deleted_at IS NOT NULL OR NEW.version_stage
        OR NEW.parse_status<>'completed' OR coalesce(NEW.metadata->>'datasource_id','')<>'');
    INSERT INTO knowledge_document_features(knowledge_id,knowledge_base_id,revision,content_hash,signature)
        SELECT NEW.id,NEW.knowledge_base_id,'','','[]' WHERE NEW.deleted_at IS NULL AND NOT NEW.version_stage
        AND NEW.parse_status='completed' AND coalesce(NEW.metadata->>'datasource_id','')=''
        ON CONFLICT(knowledge_id) DO UPDATE SET revision='',content_hash='',signature='[]',knowledge_base_id=excluded.knowledge_base_id;
END;

CREATE TRIGGER document_features_change AFTER UPDATE OF knowledge_base_id,deleted_at,parse_status,file_path ON knowledges
WHEN NEW.type='file' AND (OLD.parse_status IS NOT NEW.parse_status OR OLD.deleted_at IS NOT NEW.deleted_at
    OR OLD.knowledge_base_id IS NOT NEW.knowledge_base_id OR OLD.file_path IS NOT NEW.file_path)
BEGIN
    DELETE FROM knowledge_document_features WHERE knowledge_id=NEW.id AND (NEW.deleted_at IS NOT NULL OR NEW.version_stage
        OR NEW.parse_status<>'completed' OR coalesce(NEW.metadata->>'datasource_id','')<>'');
    INSERT INTO knowledge_document_features(knowledge_id,knowledge_base_id,revision,content_hash,signature)
        SELECT NEW.id,NEW.knowledge_base_id,'','','[]' WHERE NEW.deleted_at IS NULL AND NOT NEW.version_stage
        AND NEW.parse_status='completed' AND coalesce(NEW.metadata->>'datasource_id','')=''
        ON CONFLICT(knowledge_id) DO UPDATE SET revision='',content_hash='',signature='[]',knowledge_base_id=excluded.knowledge_base_id;
    DELETE FROM knowledge_versions WHERE NEW.deleted_at IS NOT NULL AND knowledge_id=NEW.id;
    UPDATE knowledge_versions SET knowledge_base_id=NEW.knowledge_base_id WHERE OLD.knowledge_base_id<>NEW.knowledge_base_id AND knowledge_id=NEW.id;
    UPDATE chunk_revisions SET knowledge_base_id=NEW.knowledge_base_id WHERE OLD.knowledge_base_id<>NEW.knowledge_base_id AND knowledge_id=NEW.id;
    UPDATE knowledge_update_items SET status='superseded',revision=revision+1,processed_at=CURRENT_TIMESTAMP
        WHERE (NEW.deleted_at IS NOT NULL OR OLD.knowledge_base_id<>NEW.knowledge_base_id) AND status='pending'
        AND knowledge_base_id=OLD.knowledge_base_id AND (knowledge_id=NEW.id OR id IN (SELECT item_id FROM knowledge_update_candidates WHERE knowledge_id=NEW.id));
END;

CREATE TRIGGER document_features_edit AFTER UPDATE OF content_revision,content,deleted_at ON chunks
WHEN NEW.chunk_type IN ('text','image_ocr') AND (OLD.content_revision IS NOT NEW.content_revision OR OLD.content IS NOT NEW.content OR OLD.deleted_at IS NOT NEW.deleted_at)
BEGIN
    UPDATE knowledge_document_features SET revision='',content_hash='',signature='[]' WHERE knowledge_id=NEW.knowledge_id AND revision<>'';
END;
