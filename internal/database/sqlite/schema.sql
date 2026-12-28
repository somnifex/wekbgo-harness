CREATE TABLE wekbgo_schema (
    format text PRIMARY KEY CHECK (format = 'standalone-v2'),
    document_updates smallint NOT NULL DEFAULT 0
);

CREATE TABLE audit_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    actor_user_id TEXT DEFAULT '' NOT NULL,
    actor_role TEXT DEFAULT '' NOT NULL,
    action TEXT NOT NULL,
    target_type TEXT DEFAULT '' NOT NULL,
    target_id TEXT DEFAULT '' NOT NULL,
    target_user_id TEXT DEFAULT '' NOT NULL,
    request_path TEXT DEFAULT '' NOT NULL,
    request_method TEXT DEFAULT '' NOT NULL,
    outcome TEXT DEFAULT 'success' NOT NULL,
    details BLOB CHECK (details IS NULL OR json_valid(CAST(details AS TEXT))) DEFAULT '{}' NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    scope_type TEXT DEFAULT '' NOT NULL,
    scope_id TEXT DEFAULT '' NOT NULL
);

CREATE TABLE auth_tokens (
    close_digest text,
    close_expires_at datetime,
    id TEXT DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))) NOT NULL,
    user_id TEXT NOT NULL,
    token text NOT NULL,
    token_type TEXT NOT NULL,
    expires_at datetime NOT NULL,
    is_revoked boolean CHECK (is_revoked IN (0,1)) DEFAULT false NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE chunk_images (
    chunk_id TEXT NOT NULL,
    image_index integer NOT NULL,
    knowledge_base_id TEXT NOT NULL,
    knowledge_id TEXT NOT NULL,
    chunk_type TEXT DEFAULT '' NOT NULL,
    image_key text NOT NULL,
    url text DEFAULT '' NOT NULL,
    original_url text DEFAULT '' NOT NULL,
    caption text DEFAULT '' NOT NULL,
    ocr_text text DEFAULT '' NOT NULL,
    attrs BLOB CHECK (attrs IS NULL OR json_valid(CAST(attrs AS TEXT))) DEFAULT '{}' NOT NULL,
    is_enabled boolean CHECK (is_enabled IN (0,1)) DEFAULT true NOT NULL,
    status integer DEFAULT 0 NOT NULL,
    created_at datetime,
    updated_at datetime,
    PRIMARY KEY (chunk_id, image_index)
);

CREATE TABLE chunk_revisions (
    id TEXT NOT NULL,
    knowledge_base_id TEXT NOT NULL,
    knowledge_id TEXT NOT NULL,
    chunk_id TEXT NOT NULL,
    revision integer NOT NULL,
    content text DEFAULT '' NOT NULL,
    is_enabled boolean CHECK (is_enabled IN (0,1)) DEFAULT true NOT NULL,
    editor_id TEXT DEFAULT '' NOT NULL,
    edit_source TEXT DEFAULT 'user' NOT NULL,
    edited_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE chunks (
    id TEXT DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))) NOT NULL,
    knowledge_base_id TEXT NOT NULL,
    knowledge_id TEXT NOT NULL,
    content text NOT NULL,
    chunk_index integer NOT NULL,
    is_enabled boolean CHECK (is_enabled IN (0,1)) DEFAULT true NOT NULL,
    start_at integer NOT NULL,
    end_at integer NOT NULL,
    pre_chunk_id TEXT,
    next_chunk_id TEXT,
    chunk_type TEXT DEFAULT 'text' NOT NULL,
    parent_chunk_id TEXT,
    image_info text,
    relation_chunks BLOB CHECK (relation_chunks IS NULL OR json_valid(CAST(relation_chunks AS TEXT))),
    indirect_relation_chunks BLOB CHECK (indirect_relation_chunks IS NULL OR json_valid(CAST(indirect_relation_chunks AS TEXT))),
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime,
    metadata BLOB CHECK (metadata IS NULL OR json_valid(CAST(metadata AS TEXT))),
    tag_id TEXT,
    status integer DEFAULT 0 NOT NULL,
    content_hash TEXT,
    flags integer DEFAULT 1 NOT NULL,
    seq_id bigint NOT NULL,
    video_info text,
    source_content text DEFAULT '' NOT NULL,
    content_revision integer DEFAULT 0 NOT NULL,
    index_status TEXT DEFAULT 'ready' NOT NULL,
    last_editor_id TEXT DEFAULT '' NOT NULL,
    context_header text DEFAULT '' NOT NULL,
    source_locators BLOB CHECK (source_locators IS NULL OR json_valid(CAST(source_locators AS TEXT))),
    PRIMARY KEY (id)
);

CREATE TABLE data_sources (
    id TEXT NOT NULL,
    knowledge_base_id TEXT NOT NULL,
    name TEXT NOT NULL,
    type TEXT NOT NULL,
    config BLOB CHECK (config IS NULL OR json_valid(CAST(config AS TEXT))),
    sync_schedule TEXT,
    sync_mode TEXT DEFAULT 'incremental',
    status TEXT DEFAULT 'active',
    conflict_strategy TEXT DEFAULT 'overwrite',
    sync_deletions boolean CHECK (sync_deletions IN (0,1)) DEFAULT true,
    last_sync_at datetime,
    last_sync_cursor BLOB CHECK (last_sync_cursor IS NULL OR json_valid(CAST(last_sync_cursor AS TEXT))),
    last_sync_result BLOB CHECK (last_sync_result IS NULL OR json_valid(CAST(last_sync_result AS TEXT))),
    error_message text,
    sync_log_retention_days integer DEFAULT 30,
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime,
    PRIMARY KEY (id)
);

CREATE TABLE kb_permissions (
    kb_id TEXT NOT NULL,
    revision bigint NOT NULL,
    visibility TEXT NOT NULL DEFAULT 'restricted' CHECK (visibility IN ('restricted','all_users')),
    published boolean CHECK (published IN (0,1)) NOT NULL DEFAULT false,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT kb_permissions_revision_check CHECK ((revision > 0)),
    PRIMARY KEY (kb_id),
    FOREIGN KEY (kb_id) REFERENCES knowledge_bases(id) ON DELETE CASCADE
);

CREATE TABLE knowledge_bases (
    id TEXT DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))) NOT NULL,
    name TEXT NOT NULL,
    description text,
    chunking_config BLOB CHECK (chunking_config IS NULL OR json_valid(CAST(chunking_config AS TEXT))) DEFAULT '{"chunk_size": 512, "chunk_overlap": 50, "split_markers": ["\n\n", "\n", "。"], "keep_separator": true}' NOT NULL,
    image_processing_config BLOB CHECK (image_processing_config IS NULL OR json_valid(CAST(image_processing_config AS TEXT))) DEFAULT '{"model_id": "", "enable_multimodal": false}' NOT NULL,
    embedding_model_id TEXT NOT NULL,
    summary_model_id TEXT NOT NULL,
    vlm_config BLOB CHECK (vlm_config IS NULL OR json_valid(CAST(vlm_config AS TEXT))) DEFAULT '{}' NOT NULL,
    extract_config BLOB CHECK (extract_config IS NULL OR json_valid(CAST(extract_config AS TEXT))),
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime,
    is_temporary boolean CHECK (is_temporary IN (0,1)) DEFAULT false NOT NULL,
    type TEXT DEFAULT 'document' NOT NULL,
    faq_config BLOB CHECK (faq_config IS NULL OR json_valid(CAST(faq_config AS TEXT))),
    question_generation_config BLOB CHECK (question_generation_config IS NULL OR json_valid(CAST(question_generation_config AS TEXT))),
    storage_provider_config BLOB CHECK (storage_provider_config IS NULL OR json_valid(CAST(storage_provider_config AS TEXT))),
    is_pinned boolean CHECK (is_pinned IN (0,1)) DEFAULT false NOT NULL,
    pinned_at datetime,
    asr_config BLOB CHECK (asr_config IS NULL OR json_valid(CAST(asr_config AS TEXT))),
    vector_store_id TEXT,
    wiki_config BLOB CHECK (wiki_config IS NULL OR json_valid(CAST(wiki_config AS TEXT))),
    indexing_strategy BLOB CHECK (indexing_strategy IS NULL OR json_valid(CAST(indexing_strategy AS TEXT))),
    creator_id TEXT,
    storage_backend_id TEXT,
    auto_tag_config BLOB CHECK (auto_tag_config IS NULL OR json_valid(CAST(auto_tag_config AS TEXT))),
    profile_config BLOB CHECK (profile_config IS NULL OR json_valid(CAST(profile_config AS TEXT))),
    generated_profile BLOB CHECK (generated_profile IS NULL OR json_valid(CAST(generated_profile AS TEXT))),
    update_threshold smallint CHECK (update_threshold BETWEEN 1 AND 100),
    PRIMARY KEY (id)
);

CREATE TABLE knowledge_processing_spans (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    knowledge_id TEXT NOT NULL,
    attempt integer DEFAULT 1 NOT NULL,
    span_id TEXT NOT NULL,
    parent_span_id TEXT,
    name TEXT NOT NULL,
    kind TEXT NOT NULL,
    status TEXT NOT NULL,
    input BLOB CHECK (input IS NULL OR json_valid(CAST(input AS TEXT))),
    output BLOB CHECK (output IS NULL OR json_valid(CAST(output AS TEXT))),
    metadata BLOB CHECK (metadata IS NULL OR json_valid(CAST(metadata AS TEXT))),
    error_code TEXT,
    error_message text,
    error_detail text,
    started_at datetime,
    finished_at datetime,
    duration_ms bigint,
    created_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    UNIQUE (knowledge_id, attempt, span_id)
);

CREATE TABLE knowledge_tag_relations (
    knowledge_id TEXT NOT NULL,
    tag_id TEXT NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (knowledge_id, tag_id)
);

CREATE TABLE knowledge_tags (
    id TEXT NOT NULL,
    knowledge_base_id TEXT NOT NULL,
    name TEXT NOT NULL,
    color TEXT,
    sort_order integer DEFAULT 0 NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime,
    seq_id bigint NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE knowledges (
    id TEXT DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))) NOT NULL,
    knowledge_base_id TEXT NOT NULL,
    type TEXT NOT NULL,
    title TEXT NOT NULL,
    description text,
    source TEXT NOT NULL,
    parse_status TEXT DEFAULT 'unprocessed' NOT NULL,
    enable_status TEXT DEFAULT 'enabled' NOT NULL,
    embedding_model_id TEXT,
    file_name TEXT,
    file_type TEXT,
    file_size bigint,
    file_path text,
    file_hash TEXT,
    storage_size bigint DEFAULT 0 NOT NULL,
    metadata BLOB CHECK (metadata IS NULL OR json_valid(CAST(metadata AS TEXT))),
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    processed_at datetime,
    error_message text,
    deleted_at datetime,
    summary_status TEXT DEFAULT 'none',
    last_faq_import_result json,
    channel TEXT DEFAULT 'web' NOT NULL,
    pending_subtasks_count integer DEFAULT 0 NOT NULL,
    custom_metadata BLOB CHECK (custom_metadata IS NULL OR json_valid(CAST(custom_metadata AS TEXT))) DEFAULT '{}' NOT NULL,
    folder_path TEXT DEFAULT '' NOT NULL,
    profile BLOB CHECK (profile IS NULL OR json_valid(CAST(profile AS TEXT))),
    source_file_hash TEXT,
    version_stage boolean CHECK (version_stage IN (0,1)) NOT NULL DEFAULT false,
    PRIMARY KEY (id)
);

CREATE TABLE mcp_endpoints (
    id TEXT DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))) NOT NULL,
    name TEXT DEFAULT '' NOT NULL,
    description text DEFAULT '' NOT NULL,
    enabled boolean CHECK (enabled IN (0,1)) DEFAULT true NOT NULL,
    token_hash TEXT DEFAULT '' NOT NULL,
    token_hint TEXT DEFAULT '' NOT NULL,
    knowledge_base_ids BLOB CHECK (knowledge_base_ids IS NULL OR json_valid(CAST(knowledge_base_ids AS TEXT))) DEFAULT '[]' NOT NULL,
    tools BLOB CHECK (tools IS NULL OR json_valid(CAST(tools AS TEXT))) DEFAULT '[]' NOT NULL,
    default_agent_id TEXT DEFAULT '' NOT NULL,
    rate_limit_per_minute integer DEFAULT 60 NOT NULL,
    last_used_at datetime,
    created_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deleted_at datetime,
    holder_user_id TEXT,
    action_mode TEXT NOT NULL DEFAULT 'inherit'
        CHECK (action_mode IN ('inherit','restricted')),
    allowed_actions BLOB CHECK (allowed_actions IS NULL OR json_valid(CAST(allowed_actions AS TEXT))),
    expires_at datetime,
    authorization_status TEXT NOT NULL DEFAULT 'pending_assignment'
        CHECK (authorization_status IN ('role_bound','pending_assignment','revoked')),
    PRIMARY KEY (id),
    FOREIGN KEY (holder_user_id) REFERENCES users(id) ON DELETE SET NULL
);

CREATE TABLE model_catalog_configs (
    standalone boolean CHECK (standalone IN (0,1)) DEFAULT true NOT NULL,
    id integer NOT NULL,
    version bigint DEFAULT 0 NOT NULL,
    "overlay" BLOB CHECK ("overlay" IS NULL OR json_valid(CAST("overlay" AS TEXT))) NOT NULL,
    history BLOB CHECK (history IS NULL OR json_valid(CAST(history AS TEXT))) NOT NULL,
    updated_by TEXT DEFAULT '' NOT NULL,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT model_catalog_configs_id_check CHECK ((id = 1)),
    PRIMARY KEY (id)
);

CREATE TABLE model_channels (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    provider TEXT NOT NULL,
    source TEXT NOT NULL CHECK (source = 'remote'),
    base_url text NOT NULL DEFAULT '',
    interface_type text NOT NULL DEFAULT '',
    extra_config BLOB CHECK (extra_config IS NULL OR json_valid(CAST(extra_config AS TEXT))),
    secrets text NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('active','disabled')),
    is_builtin boolean CHECK (is_builtin IN (0,1)) NOT NULL DEFAULT false,
    managed_by TEXT NOT NULL DEFAULT '',
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime
);

CREATE TABLE models (
    channel_id TEXT NOT NULL CONSTRAINT fk_models_channel_id REFERENCES model_channels(id) ON DELETE RESTRICT,
    id TEXT DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))) NOT NULL,
    name TEXT NOT NULL,
    display_name TEXT DEFAULT '' NOT NULL,
    type TEXT NOT NULL,
    source TEXT NOT NULL,
    description text,
    parameters BLOB CHECK (parameters IS NULL OR json_valid(CAST(parameters AS TEXT))) NOT NULL,
    is_default boolean CHECK (is_default IN (0,1)) DEFAULT false NOT NULL,
    status TEXT DEFAULT 'active' NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime,
    is_builtin boolean CHECK (is_builtin IN (0,1)) DEFAULT false NOT NULL,
    managed_by TEXT DEFAULT '' NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE resource_access_grants (
    id TEXT NOT NULL,
    token_hash TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    access_scope TEXT DEFAULT 'read' NOT NULL,
    expires_at datetime NOT NULL,
    revoked_at datetime,
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    UNIQUE (token_hash),
    FOREIGN KEY (resource_id) REFERENCES resources(id) ON DELETE CASCADE
);

CREATE TABLE resource_bindings (
    id TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    owner_type TEXT NOT NULL,
    owner_id TEXT NOT NULL,
    relation TEXT DEFAULT 'attachment' NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    FOREIGN KEY (resource_id) REFERENCES resources(id) ON DELETE CASCADE
);

CREATE TABLE resources (
    id TEXT NOT NULL,
    handle TEXT NOT NULL,
    storage_backend_id TEXT NOT NULL,
    provider TEXT NOT NULL,
    physical_path text NOT NULL,
    location_hash TEXT NOT NULL,
    kind TEXT DEFAULT 'file' NOT NULL,
    mime_type TEXT DEFAULT '' NOT NULL,
    original_name TEXT DEFAULT '' NOT NULL,
    size bigint DEFAULT 0 NOT NULL,
    content_hash TEXT DEFAULT '' NOT NULL,
    lifecycle TEXT DEFAULT 'persistent' NOT NULL,
    expires_at datetime,
    state TEXT DEFAULT 'active' NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime,
    CONSTRAINT resources_storage_backend_id_check CHECK (((storage_backend_id) <> '')),
    UNIQUE (handle),
    PRIMARY KEY (id)
);

CREATE TABLE storage_backends (
    is_default boolean CHECK (is_default IN (0,1)) DEFAULT false NOT NULL,
    id TEXT NOT NULL,
    name TEXT NOT NULL,
    provider TEXT NOT NULL,
    config BLOB CHECK (config IS NULL OR json_valid(CAST(config AS TEXT))) DEFAULT '{}' NOT NULL,
    source TEXT DEFAULT 'user' NOT NULL,
    status TEXT DEFAULT 'active' NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime,
    PRIMARY KEY (id)
);

CREATE TABLE sync_logs (
    id TEXT NOT NULL,
    data_source_id TEXT NOT NULL,
    status TEXT NOT NULL,
    started_at datetime DEFAULT CURRENT_TIMESTAMP,
    finished_at datetime,
    items_total integer DEFAULT 0,
    items_created integer DEFAULT 0,
    items_updated integer DEFAULT 0,
    items_deleted integer DEFAULT 0,
    items_skipped integer DEFAULT 0,
    items_failed integer DEFAULT 0,
    error_message text,
    result BLOB CHECK (result IS NULL OR json_valid(CAST(result AS TEXT))),
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    FOREIGN KEY (data_source_id) REFERENCES data_sources(id) ON DELETE CASCADE
);

CREATE TABLE system_settings (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    key TEXT NOT NULL,
    value BLOB CHECK (value IS NULL OR json_valid(CAST(value AS TEXT))) NOT NULL,
    value_type TEXT NOT NULL,
    category TEXT NOT NULL,
    description text DEFAULT '' NOT NULL,
    is_secret boolean CHECK (is_secret IN (0,1)) DEFAULT false NOT NULL,
    requires_restart boolean CHECK (requires_restart IN (0,1)) DEFAULT false NOT NULL,
    last_modified_by TEXT DEFAULT '' NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    UNIQUE (key)
);

CREATE TABLE task_dead_letters (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_type TEXT NOT NULL,
    scope TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    related_id TEXT DEFAULT '' NOT NULL,
    payload BLOB CHECK (payload IS NULL OR json_valid(CAST(payload AS TEXT))) NOT NULL,
    last_error text DEFAULT '' NOT NULL,
    fail_count integer NOT NULL,
    failed_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL
);

CREATE TABLE task_pending_ops (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_type TEXT NOT NULL,
    scope TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    op TEXT NOT NULL,
    dedup_key TEXT DEFAULT '' NOT NULL,
    payload BLOB CHECK (payload IS NULL OR json_valid(CAST(payload AS TEXT))) DEFAULT '{}' NOT NULL,
    fail_count integer DEFAULT 0 NOT NULL,
    enqueued_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    claimed_at datetime
);

CREATE TABLE api_keys (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    key_hash TEXT NOT NULL,
    api_key text DEFAULT '' NOT NULL,
    knowledge_base_ids BLOB CHECK (knowledge_base_ids IS NULL OR json_valid(CAST(knowledge_base_ids AS TEXT))) DEFAULT '[]' NOT NULL,
    capabilities BLOB CHECK (capabilities IS NULL OR json_valid(CAST(capabilities AS TEXT))) DEFAULT '[]' NOT NULL,
    last_used_at datetime,
    expires_at datetime,
    revoked_at datetime,
    created_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    scope_type TEXT DEFAULT 'application' NOT NULL CHECK (scope_type IN ('application', 'platform')),
    owner_id TEXT,
    holder_user_id TEXT,
    holder_type TEXT NOT NULL DEFAULT 'user'
        CHECK (holder_type IN ('user','service_account','platform')),
    holder_id TEXT,
    action_mode TEXT NOT NULL DEFAULT 'inherit'
        CHECK (action_mode IN ('inherit','restricted')),
    allowed_actions BLOB CHECK (allowed_actions IS NULL OR json_valid(CAST(allowed_actions AS TEXT))),
    authorization_status TEXT NOT NULL DEFAULT 'pending_assignment'
        CHECK (authorization_status IN ('role_bound','pending_assignment','revoked')),
    UNIQUE (key_hash),
    FOREIGN KEY (holder_user_id) REFERENCES users(id) ON DELETE SET NULL
);

CREATE TABLE user_kb_pins (
    user_id TEXT NOT NULL,
    kb_id TEXT NOT NULL,
    pinned_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    PRIMARY KEY (user_id, kb_id)
);

CREATE TABLE user_resource_favorites (
    user_id TEXT NOT NULL,
    resource_type TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    PRIMARY KEY (user_id, resource_type, resource_id)
);

CREATE TABLE users (
    oidc_issuer text NOT NULL DEFAULT '',
    oidc_subject text NOT NULL DEFAULT '',
    id TEXT DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))) NOT NULL,
    username TEXT NOT NULL,
    email TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    avatar TEXT,
    is_active boolean CHECK (is_active IN (0,1)) DEFAULT true NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime,
    preferences BLOB CHECK (preferences IS NULL OR json_valid(CAST(preferences AS TEXT))) DEFAULT '{}' NOT NULL,
    is_system_admin boolean CHECK (is_system_admin IN (0,1)) DEFAULT false NOT NULL,
    UNIQUE (email),
    PRIMARY KEY (id),
    UNIQUE (username)
);

CREATE TABLE vector_stores (
    id TEXT NOT NULL,
    name TEXT NOT NULL,
    engine_type TEXT NOT NULL,
    connection_config BLOB CHECK (connection_config IS NULL OR json_valid(CAST(connection_config AS TEXT))) DEFAULT '{}' NOT NULL,
    index_config BLOB CHECK (index_config IS NULL OR json_valid(CAST(index_config AS TEXT))) DEFAULT '{}' NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime,
    PRIMARY KEY (id)
);

CREATE TABLE wiki_folders (
    id TEXT NOT NULL,
    knowledge_base_id TEXT NOT NULL,
    parent_id TEXT DEFAULT '' NOT NULL,
    name TEXT NOT NULL,
    path TEXT DEFAULT '' NOT NULL,
    depth integer DEFAULT 0 NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deleted_at datetime,
    PRIMARY KEY (id)
);

CREATE TABLE wiki_page_issues (
    id TEXT NOT NULL,
    knowledge_base_id TEXT NOT NULL,
    slug TEXT NOT NULL,
    issue_type TEXT NOT NULL,
    description text NOT NULL,
    suspected_knowledge_ids BLOB CHECK (suspected_knowledge_ids IS NULL OR json_valid(CAST(suspected_knowledge_ids AS TEXT))),
    status TEXT DEFAULT 'pending' NOT NULL,
    reported_by TEXT NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime,
    PRIMARY KEY (id)
);

CREATE TABLE wiki_page_revisions (
    id TEXT NOT NULL,
    knowledge_base_id TEXT NOT NULL,
    page_id TEXT NOT NULL,
    slug TEXT NOT NULL,
    version integer NOT NULL,
    title TEXT DEFAULT '' NOT NULL,
    page_type TEXT DEFAULT 'summary' NOT NULL,
    status TEXT DEFAULT 'published' NOT NULL,
    content text DEFAULT '' NOT NULL,
    summary text DEFAULT '' NOT NULL,
    aliases BLOB CHECK (aliases IS NULL OR json_valid(CAST(aliases AS TEXT))) DEFAULT '[]',
    edit_source TEXT DEFAULT '' NOT NULL,
    editor_id TEXT DEFAULT '' NOT NULL,
    edited_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE wiki_pages (
    id TEXT NOT NULL,
    knowledge_base_id TEXT NOT NULL,
    slug TEXT NOT NULL,
    title TEXT DEFAULT '' NOT NULL,
    page_type TEXT DEFAULT 'summary' NOT NULL,
    status TEXT DEFAULT 'published' NOT NULL,
    content text DEFAULT '' NOT NULL,
    summary text DEFAULT '' NOT NULL,
    parent_slug TEXT DEFAULT '' NOT NULL,
    folder_id TEXT DEFAULT '' NOT NULL,
    category_path BLOB CHECK (category_path IS NULL OR json_valid(CAST(category_path AS TEXT))) DEFAULT '[]',
    wiki_path TEXT DEFAULT '' NOT NULL,
    depth integer DEFAULT 0 NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    source_refs BLOB CHECK (source_refs IS NULL OR json_valid(CAST(source_refs AS TEXT))) DEFAULT '[]',
    chunk_refs BLOB CHECK (chunk_refs IS NULL OR json_valid(CAST(chunk_refs AS TEXT))) DEFAULT '[]',
    in_links BLOB CHECK (in_links IS NULL OR json_valid(CAST(in_links AS TEXT))) DEFAULT '[]',
    out_links BLOB CHECK (out_links IS NULL OR json_valid(CAST(out_links AS TEXT))) DEFAULT '[]',
    page_metadata BLOB CHECK (page_metadata IS NULL OR json_valid(CAST(page_metadata AS TEXT))) DEFAULT '{}',
    aliases BLOB CHECK (aliases IS NULL OR json_valid(CAST(aliases AS TEXT))) DEFAULT '[]',
    version integer DEFAULT 1 NOT NULL,
    created_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at datetime DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deleted_at datetime,
    last_edit_source TEXT DEFAULT '' NOT NULL,
    last_editor_id TEXT DEFAULT '' NOT NULL,
    PRIMARY KEY (id)
);

CREATE TABLE task_scopes (
    id TEXT PRIMARY KEY, kind text NOT NULL, source_id TEXT NOT NULL,
 target_id TEXT NOT NULL DEFAULT '', create_target boolean CHECK (create_target IN (0,1)) NOT NULL DEFAULT false,
 user_id text NOT NULL DEFAULT '', key_id bigint NOT NULL DEFAULT 0,
 faq_cleanup BLOB CHECK (faq_cleanup IS NULL OR json_valid(CAST(faq_cleanup AS TEXT))),
 mapping_version bigint NOT NULL DEFAULT 0, payload_hash TEXT NOT NULL, created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
 CHECK (source_id <> '' AND (user_id <> '' OR key_id > 0))
);

CREATE TABLE storage_usage (
    object_bytes bigint NOT NULL DEFAULT 0 CHECK (object_bytes >= 0),
    index_bytes bigint NOT NULL DEFAULT 0 CHECK (index_bytes >= 0)
);

CREATE TABLE roles (
    id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))),
    code TEXT NOT NULL,
    name TEXT NOT NULL,
    description text NOT NULL DEFAULT '',
    kind TEXT NOT NULL CHECK (kind IN ('business','iam','hybrid')),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
    assignable_to_key boolean CHECK (assignable_to_key IN (0,1)) NOT NULL DEFAULT false,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by TEXT,
    created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime
);

CREATE TABLE role_permissions (
    role_id TEXT NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    action TEXT NOT NULL,
    allowed boolean CHECK (allowed IN (0,1)) NOT NULL DEFAULT true,
    delegable boolean CHECK (delegable IN (0,1)) NOT NULL DEFAULT false,
    created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (role_id, action),
    CHECK (allowed OR delegable)
);

CREATE TABLE user_roles (
    id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))),
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role_id TEXT NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    starts_at datetime,
    expires_at datetime,
    granted_by TEXT,
    revoked_at datetime,
    revoked_by TEXT,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CHECK (expires_at IS NULL OR starts_at IS NULL OR expires_at > starts_at)
);

CREATE TABLE role_management_scopes (
    id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))),
    role_id TEXT NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    resource_type TEXT NOT NULL CHECK (resource_type IN ('user','role','knowledge_base','all')),
    resource_id TEXT NOT NULL DEFAULT '',
    created_by TEXT,
    created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (role_id, resource_type, resource_id)
);

CREATE TABLE service_accounts (
    id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))),
    name TEXT NOT NULL,
    description text NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at datetime
);

CREATE TABLE service_account_roles (
    id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))),
    service_account_id TEXT NOT NULL REFERENCES service_accounts(id) ON DELETE CASCADE,
    role_id TEXT NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    granted_by TEXT,
    revoked_at datetime,
    revoked_by TEXT,
    created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE kb_role_grants (
    id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))),
    kb_id TEXT NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
    role_id TEXT NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    mode TEXT NOT NULL CHECK (mode IN ('inherit','restricted')),
    permissions BLOB CHECK (permissions IS NULL OR json_valid(CAST(permissions AS TEXT))),
    starts_at datetime,
    expires_at datetime,
    granted_by TEXT,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CHECK (expires_at IS NULL OR starts_at IS NULL OR expires_at > starts_at),
    CHECK ((mode = 'inherit' AND permissions IS NULL) OR
           (mode = 'restricted' AND permissions IS NOT NULL AND json_type(permissions) = 'array')),
    UNIQUE (kb_id, role_id)
);

CREATE TABLE kb_user_grants (
    id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))),
    kb_id TEXT NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    permissions BLOB CHECK (permissions IS NULL OR json_valid(CAST(permissions AS TEXT))) NOT NULL CHECK (json_type(permissions) = 'array'),
    reason text NOT NULL DEFAULT '',
    starts_at datetime,
    expires_at datetime,
    granted_by TEXT,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CHECK (expires_at IS NULL OR starts_at IS NULL OR expires_at > starts_at),
    UNIQUE (kb_id, user_id)
);

CREATE TABLE kb_owners (
    kb_id TEXT NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    granted_by TEXT,
    created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (kb_id, user_id)
);

CREATE TABLE api_key_roles (
    id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))),
    api_key_id bigint NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
    user_role_id TEXT REFERENCES user_roles(id) ON DELETE RESTRICT,
    service_account_role_id TEXT REFERENCES service_account_roles(id) ON DELETE RESTRICT,
    created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CHECK ((user_role_id IS NOT NULL) <> (service_account_role_id IS NOT NULL))
);

CREATE TABLE mcp_endpoint_roles (
    endpoint_id TEXT NOT NULL REFERENCES mcp_endpoints(id) ON DELETE CASCADE,
    user_role_id TEXT NOT NULL REFERENCES user_roles(id) ON DELETE RESTRICT,
    created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (endpoint_id, user_role_id)
);

CREATE TABLE knowledge_detection_batches (
    id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))),
    knowledge_base_id TEXT NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
    initiator_id TEXT NOT NULL, client_id TEXT NOT NULL,
    threshold smallint NOT NULL CHECK (threshold BETWEEN 1 AND 100),
    created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (knowledge_base_id, initiator_id, client_id)
);

CREATE TABLE knowledge_detection_tasks (
    id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))), batch_id TEXT NOT NULL REFERENCES knowledge_detection_batches ON DELETE CASCADE,
    knowledge_base_id TEXT NOT NULL, knowledge_id TEXT NOT NULL, item_key TEXT NOT NULL,
    mode text NOT NULL, threshold smallint NOT NULL CHECK (threshold BETWEEN 1 AND 100),
    file_name text NOT NULL, file_type text NOT NULL, folder_path text NOT NULL DEFAULT '',
    file_hash text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'waiting',
    target_id TEXT NOT NULL DEFAULT '', target_revision text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '',
    uploaded_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    error_message text NOT NULL DEFAULT '', next_run_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    attempt integer NOT NULL DEFAULT 0, created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (batch_id, item_key)
);

CREATE TABLE knowledge_document_features (
    knowledge_id TEXT PRIMARY KEY REFERENCES knowledges(id) ON DELETE CASCADE,
    knowledge_base_id TEXT NOT NULL, revision text NOT NULL, content_hash text NOT NULL,
    signature TEXT CHECK (json_type(signature)='array') NOT NULL, updated_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    hash_retry_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE knowledge_update_items (
    id TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))||'-'||hex(randomblob(2))||'-4'||substr(hex(randomblob(2)),2)||'-8'||substr(hex(randomblob(2)),2)||'-'||hex(randomblob(6)))), task_id TEXT NOT NULL UNIQUE REFERENCES knowledge_detection_tasks ON DELETE CASCADE,
    knowledge_base_id TEXT NOT NULL, knowledge_id TEXT NOT NULL,
    source_revision text NOT NULL, match_type text NOT NULL, status text NOT NULL DEFAULT 'pending', revision integer NOT NULL DEFAULT 1,
    processed_by TEXT NOT NULL DEFAULT '', processed_at datetime, created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    target_id TEXT NOT NULL DEFAULT '',
    target_name text NOT NULL DEFAULT '',
    target_score REAL
);

CREATE TABLE knowledge_update_candidates (
    item_id TEXT NOT NULL REFERENCES knowledge_update_items ON DELETE CASCADE, knowledge_id TEXT NOT NULL,
    revision text NOT NULL, similarity REAL NOT NULL, source_coverage REAL, target_coverage REAL,
    pair_key text NOT NULL, dismissed boolean CHECK (dismissed IN (0,1)) NOT NULL DEFAULT false,
    block_pairs BLOB CHECK (block_pairs IS NULL OR json_valid(CAST(block_pairs AS TEXT))), PRIMARY KEY(item_id,knowledge_id)
);

CREATE TABLE knowledge_versions (
    knowledge_id TEXT NOT NULL REFERENCES knowledges(id) ON DELETE CASCADE, version_number integer NOT NULL,
    knowledge_base_id TEXT NOT NULL, file_name text NOT NULL, file_size bigint NOT NULL, file_path text NOT NULL,
    snapshot BLOB, source_id TEXT NOT NULL DEFAULT '', note text NOT NULL DEFAULT '',
    created_by TEXT NOT NULL DEFAULT '', created_at datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,
    image_paths TEXT CHECK (json_type(image_paths)='array') NOT NULL DEFAULT '[]',
    PRIMARY KEY(knowledge_id,version_number)
);

CREATE TABLE knowledge_version_maintenance (
    id TEXT PRIMARY KEY, knowledge_base_id TEXT NOT NULL, knowledge_id TEXT NOT NULL,
    vector_store_id TEXT, dimension integer NOT NULL, kb_type text NOT NULL,
    chunk_ids TEXT CHECK (json_type(chunk_ids)='array') NOT NULL, version_number integer NOT NULL DEFAULT 0,
    source_id TEXT NOT NULL DEFAULT '', enrich boolean CHECK (enrich IN (0,1)) NOT NULL DEFAULT false,
    next_run_at datetime NOT NULL
);

CREATE UNIQUE INDEX idx_model_channels_name ON model_channels (lower(name)) WHERE deleted_at IS NULL;

CREATE INDEX idx_models_channel ON models (channel_id);

CREATE UNIQUE INDEX idx_models_channel_type_name ON models (channel_id, type, name) WHERE deleted_at IS NULL;

CREATE UNIQUE INDEX users_oidc_identity ON users(oidc_issuer,oidc_subject) WHERE oidc_subject <> '';

CREATE INDEX idx_audit_logs_actor ON audit_logs (actor_user_id);

CREATE INDEX idx_audit_logs_created_at ON audit_logs (created_at);

CREATE INDEX idx_audit_logs_action ON audit_logs (action);

CREATE INDEX idx_audit_logs_scope_desc ON audit_logs (scope_type, scope_id, id DESC);

CREATE INDEX idx_auth_tokens_expires_at ON auth_tokens (expires_at);

CREATE INDEX idx_auth_tokens_token ON auth_tokens (token);

CREATE INDEX idx_auth_tokens_token_type ON auth_tokens (token_type);

CREATE INDEX idx_auth_tokens_user_id ON auth_tokens (user_id);

CREATE INDEX idx_chunk_images_copies ON chunk_images (knowledge_base_id, image_key, updated_at, chunk_id, image_index);

CREATE INDEX idx_chunk_images_listing ON chunk_images (knowledge_base_id, created_at, chunk_id, image_index);

CREATE UNIQUE INDEX idx_chunk_revisions_chunk_revision ON chunk_revisions (chunk_id, revision);

CREATE INDEX idx_chunk_revisions_chunk ON chunk_revisions (chunk_id);

CREATE INDEX idx_chunks_kb ON chunks (knowledge_base_id);

CREATE INDEX idx_chunks_knowledge_enabled ON chunks (knowledge_id, is_enabled, deleted_at);

CREATE INDEX idx_chunks_parent_id ON chunks (parent_chunk_id);

CREATE UNIQUE INDEX idx_chunks_seq_id ON chunks (seq_id);

CREATE INDEX idx_chunks_tag ON chunks (tag_id);

CREATE INDEX idx_data_sources_deleted_at ON data_sources (deleted_at);

CREATE INDEX idx_data_sources_knowledge_base_id ON data_sources (knowledge_base_id);

CREATE INDEX idx_data_sources_status ON data_sources (status);

CREATE INDEX idx_data_sources_type ON data_sources (type);

CREATE INDEX idx_knowledge_bases_storage_backend ON knowledge_bases (storage_backend_id);

CREATE INDEX idx_knowledge_bases_creator ON knowledge_bases (creator_id);

CREATE INDEX idx_knowledge_bases_vector_store ON knowledge_bases (vector_store_id);

CREATE INDEX idx_knowledge_tags_kb ON knowledge_tags (knowledge_base_id);

CREATE UNIQUE INDEX idx_knowledge_tags_kb_name ON knowledge_tags (knowledge_base_id, name);

CREATE UNIQUE INDEX idx_knowledge_tags_seq_id ON knowledge_tags (seq_id);

CREATE INDEX idx_knowledges_base_id ON knowledges (knowledge_base_id);

CREATE INDEX idx_knowledges_enable_status ON knowledges (enable_status);

CREATE INDEX idx_knowledges_folder_path ON knowledges (knowledge_base_id, folder_path);

CREATE INDEX idx_knowledges_kb_metadata_external_id ON knowledges (knowledge_base_id, ((metadata ->> 'external_id'))) WHERE (deleted_at IS NULL);

CREATE INDEX idx_knowledges_parse_status ON knowledges (parse_status);

CREATE INDEX idx_knowledges_summary_status ON knowledges (summary_status);

CREATE INDEX idx_kpspan_knowledge_attempt ON knowledge_processing_spans (knowledge_id, attempt);

CREATE INDEX idx_kpspan_parent ON knowledge_processing_spans (parent_span_id) WHERE (parent_span_id IS NOT NULL);

CREATE INDEX idx_kpspan_status_started ON knowledge_processing_spans (status, started_at);

CREATE INDEX idx_ktr_knowledge ON knowledge_tag_relations (knowledge_id);

CREATE INDEX idx_ktr_tag ON knowledge_tag_relations (tag_id);

CREATE INDEX idx_mcp_endpoints_deleted ON mcp_endpoints (deleted_at) WHERE (deleted_at IS NOT NULL);

CREATE UNIQUE INDEX idx_mcp_endpoints_token_hash ON mcp_endpoints (token_hash) WHERE (((token_hash) <> '') AND (deleted_at IS NULL));

CREATE INDEX idx_models_is_builtin ON models (is_builtin);

CREATE INDEX idx_models_managed_by_yaml ON models (managed_by) WHERE ((managed_by) <> '');

CREATE INDEX idx_models_source ON models (source);

CREATE INDEX idx_models_type ON models (type);

CREATE INDEX idx_resource_access_grants_expires ON resource_access_grants (expires_at);

CREATE INDEX idx_resource_access_grants_resource ON resource_access_grants (resource_id);

CREATE INDEX idx_resource_bindings_owner ON resource_bindings (owner_type, owner_id);

CREATE UNIQUE INDEX idx_resource_bindings_unique ON resource_bindings (resource_id, owner_type, owner_id, relation);

CREATE INDEX idx_resources_backend ON resources (storage_backend_id);

CREATE INDEX idx_resources_content_hash ON resources (storage_backend_id, content_hash) WHERE ((deleted_at IS NULL) AND ((content_hash) <> ''));

CREATE UNIQUE INDEX idx_resources_location ON resources (location_hash) WHERE (deleted_at IS NULL);

CREATE UNIQUE INDEX idx_storage_default ON storage_backends (is_default) WHERE is_default AND deleted_at IS NULL;

CREATE UNIQUE INDEX idx_storage_backends_name ON storage_backends (name) WHERE (deleted_at IS NULL);

CREATE INDEX idx_sync_logs_data_source_id ON sync_logs (data_source_id);

CREATE INDEX idx_sync_logs_started_at ON sync_logs (started_at);

CREATE INDEX idx_sync_logs_status ON sync_logs (status);

CREATE INDEX idx_system_settings_category ON system_settings (category);

CREATE INDEX idx_task_dead_letters_scope ON task_dead_letters (scope, scope_id, failed_at DESC);

CREATE INDEX idx_task_dead_letters_task_type ON task_dead_letters (task_type, failed_at DESC);

CREATE INDEX idx_task_dead_letters_failed_at ON task_dead_letters (failed_at DESC);

CREATE INDEX idx_task_pending_ops_scope ON task_pending_ops (task_type, scope, scope_id, id);

CREATE INDEX idx_api_keys_revoked_at ON api_keys (revoked_at);

CREATE INDEX idx_api_keys_scope_type ON api_keys (scope_type);

CREATE INDEX idx_user_kb_pins_user_pinned_at ON user_kb_pins (user_id, pinned_at DESC);

CREATE INDEX idx_user_resource_favorites_user_type_created_at ON user_resource_favorites (user_id, resource_type, created_at DESC);

CREATE INDEX idx_users_deleted_at ON users (deleted_at);

CREATE INDEX idx_users_is_system_admin ON users (is_system_admin);

CREATE INDEX idx_vector_stores_deleted_at ON vector_stores (deleted_at);

CREATE INDEX idx_vector_stores_engine_type ON vector_stores (engine_type);

CREATE UNIQUE INDEX idx_vector_stores_name ON vector_stores (name) WHERE (deleted_at IS NULL);

CREATE INDEX idx_wiki_folders_deleted_at ON wiki_folders (deleted_at);

CREATE INDEX idx_wiki_folders_parent ON wiki_folders (knowledge_base_id, parent_id);

CREATE UNIQUE INDEX idx_wiki_folders_parent_name ON wiki_folders (knowledge_base_id, parent_id, name) WHERE (deleted_at IS NULL);

CREATE INDEX idx_wiki_page_issues_knowledge_base_id ON wiki_page_issues (knowledge_base_id);

CREATE INDEX idx_wiki_page_issues_slug ON wiki_page_issues (slug);

CREATE INDEX idx_wiki_page_issues_status ON wiki_page_issues (status);

CREATE INDEX idx_wiki_page_revisions_kb_slug ON wiki_page_revisions (knowledge_base_id, slug);

CREATE UNIQUE INDEX idx_wiki_page_revisions_page_version ON wiki_page_revisions (page_id, version);

CREATE INDEX idx_wiki_pages_deleted_at ON wiki_pages (deleted_at);

CREATE INDEX idx_wiki_pages_folder ON wiki_pages (knowledge_base_id, folder_id);

CREATE INDEX idx_wiki_pages_folder_id ON wiki_pages (folder_id);

CREATE INDEX idx_wiki_pages_kb_id ON wiki_pages (knowledge_base_id);

CREATE UNIQUE INDEX idx_wiki_pages_kb_slug ON wiki_pages (knowledge_base_id, slug) WHERE (deleted_at IS NULL);

CREATE INDEX idx_wiki_pages_page_type ON wiki_pages (knowledge_base_id, page_type);

CREATE INDEX idx_wiki_pages_parent_slug ON wiki_pages (knowledge_base_id, parent_slug);

CREATE INDEX idx_wiki_pages_tree ON wiki_pages (knowledge_base_id, page_type, wiki_path, sort_order, title);

CREATE UNIQUE INDEX storage_usage_one_row ON storage_usage ((true));

CREATE UNIQUE INDEX idx_roles_code_active ON roles (code) WHERE deleted_at IS NULL;

CREATE UNIQUE INDEX idx_user_roles_active ON user_roles (user_id, role_id) WHERE revoked_at IS NULL;

CREATE INDEX idx_user_roles_role_active ON user_roles (role_id, user_id) WHERE revoked_at IS NULL;

CREATE UNIQUE INDEX idx_service_accounts_name_active ON service_accounts (LOWER(name)) WHERE deleted_at IS NULL;

CREATE UNIQUE INDEX idx_sa_roles_active ON service_account_roles (service_account_id, role_id) WHERE revoked_at IS NULL;

CREATE INDEX idx_sa_roles_role_active ON service_account_roles (role_id, service_account_id) WHERE revoked_at IS NULL;

CREATE INDEX idx_kb_role_grants_role ON kb_role_grants (role_id, kb_id);

CREATE INDEX idx_kb_user_grants_user ON kb_user_grants (user_id, kb_id);

CREATE UNIQUE INDEX idx_api_key_roles_user ON api_key_roles (api_key_id, user_role_id) WHERE user_role_id IS NOT NULL;

CREATE UNIQUE INDEX idx_api_key_roles_sa ON api_key_roles (api_key_id, service_account_role_id) WHERE service_account_role_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_detection_due ON knowledge_detection_tasks (next_run_at,id) WHERE status IN ('waiting','running');

CREATE INDEX IF NOT EXISTS idx_detection_kb ON knowledge_detection_tasks (knowledge_base_id,created_at DESC,id DESC);

CREATE INDEX IF NOT EXISTS idx_detection_document ON knowledge_detection_tasks (knowledge_id);

CREATE INDEX IF NOT EXISTS idx_document_exact ON knowledge_document_features (knowledge_base_id,content_hash) WHERE content_hash<>'';

CREATE INDEX IF NOT EXISTS idx_update_pending ON knowledge_update_items (knowledge_base_id,created_at DESC,id DESC) WHERE status='pending';

CREATE INDEX IF NOT EXISTS idx_update_history ON knowledge_update_items (knowledge_base_id,processed_at DESC,id DESC) WHERE status<>'pending';

CREATE UNIQUE INDEX IF NOT EXISTS idx_update_open ON knowledge_update_items (knowledge_id) WHERE status='pending' AND match_type<>'file';

CREATE INDEX IF NOT EXISTS idx_update_scores ON knowledge_update_candidates (item_id,similarity DESC,knowledge_id);

CREATE INDEX IF NOT EXISTS idx_update_pair ON knowledge_update_candidates (pair_key);

CREATE INDEX IF NOT EXISTS idx_version_source ON knowledge_versions (source_id) WHERE source_id<>'';

CREATE INDEX IF NOT EXISTS idx_feature_hash_retry ON knowledge_document_features(hash_retry_at,knowledge_id);

CREATE INDEX IF NOT EXISTS idx_version_maintenance_due ON knowledge_version_maintenance(next_run_at);

CREATE INDEX IF NOT EXISTS idx_detection_target ON knowledge_detection_tasks(target_id) WHERE target_id<>'';

CREATE INDEX IF NOT EXISTS idx_feature_dirty ON knowledge_document_features(knowledge_base_id,knowledge_id) WHERE revision='';

CREATE INDEX IF NOT EXISTS idx_update_candidate_document ON knowledge_update_candidates(knowledge_id,item_id);

CREATE INDEX IF NOT EXISTS idx_detection_batch_items ON knowledge_detection_tasks(knowledge_base_id,batch_id,created_at DESC);

CREATE INDEX IF NOT EXISTS idx_update_document ON knowledge_update_items(knowledge_id) WHERE status='pending';

CREATE INDEX IF NOT EXISTS idx_version_owner ON knowledge_versions(knowledge_base_id,knowledge_id);

CREATE INDEX IF NOT EXISTS idx_detection_upload ON knowledge_detection_tasks(knowledge_base_id,uploaded_at DESC);

CREATE INDEX IF NOT EXISTS idx_detection_abandoned ON knowledge_detection_tasks(updated_at) WHERE target_id<>'' AND status IN ('cancelled','failed');

CREATE INDEX IF NOT EXISTS idx_update_submitting ON knowledge_update_items(processed_at) WHERE status='submitting';

CREATE INDEX IF NOT EXISTS idx_knowledge_source_file ON knowledges (knowledge_base_id, (coalesce(source_file_hash,file_hash)), lower(file_type)) WHERE deleted_at IS NULL AND type='file' AND NOT version_stage;

CREATE INDEX IF NOT EXISTS idx_knowledge_scan ON knowledges (knowledge_base_id,id) WHERE deleted_at IS NULL AND type='file' AND NOT version_stage;

INSERT INTO wekbgo_schema VALUES ('standalone-v2',2);

INSERT INTO model_catalog_configs (id, version, overlay, history)
VALUES (1, 0, '{"providers":{}}', '[]');

INSERT INTO storage_usage DEFAULT VALUES;
