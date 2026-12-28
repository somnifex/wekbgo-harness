CREATE TABLE IF NOT EXISTS model_policy (
    id INTEGER PRIMARY KEY CHECK(id = 1), revision BIGINT NOT NULL, policy TEXT NOT NULL
);
INSERT INTO model_policy(id, revision, policy) VALUES (1,1,'{"failure_threshold":3,"cooldown_seconds":60,"fallbacks":{},"daily_cost":{},"monthly_cost":{}}') ON CONFLICT(id) DO NOTHING;

CREATE TABLE IF NOT EXISTS model_attempts (
    id TEXT PRIMARY KEY, day TEXT NOT NULL, started_at TIMESTAMP NOT NULL,
    model_id TEXT NOT NULL, model_name TEXT NOT NULL, channel_id TEXT NOT NULL, kind TEXT NOT NULL,
    source TEXT NOT NULL, actor TEXT NOT NULL, key_id BIGINT NOT NULL, task_id TEXT NOT NULL,
    knowledge_base_id TEXT NOT NULL, knowledge_id TEXT NOT NULL, documents TEXT NOT NULL,
    price TEXT NOT NULL, currency TEXT NOT NULL, status TEXT NOT NULL,
    tokens BIGINT NOT NULL DEFAULT 0, reserved_tokens BIGINT NOT NULL DEFAULT 0,
    cost_units BIGINT NOT NULL DEFAULT 0, reserved_units BIGINT NOT NULL DEFAULT 0,
    audio_seconds DOUBLE PRECISION NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS model_attempts_by_day ON model_attempts(day DESC, started_at DESC, id);

CREATE TABLE IF NOT EXISTS model_daily_usage (
    day TEXT NOT NULL, model_id TEXT NOT NULL, model_name TEXT NOT NULL, currency TEXT NOT NULL,
    calls BIGINT NOT NULL DEFAULT 0, estimated_calls BIGINT NOT NULL DEFAULT 0, unknown_calls BIGINT NOT NULL DEFAULT 0,
    tokens BIGINT NOT NULL DEFAULT 0, reserved_tokens BIGINT NOT NULL DEFAULT 0,
    cost_units BIGINT NOT NULL DEFAULT 0, reserved_units BIGINT NOT NULL DEFAULT 0,
    audio_seconds DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (day,model_id,currency)
);

CREATE TABLE IF NOT EXISTS model_circuits (
    model_id TEXT NOT NULL, channel_id TEXT NOT NULL, revision BIGINT NOT NULL,
    failures INTEGER NOT NULL DEFAULT 0, blocked_until BIGINT NOT NULL DEFAULT 0, probe TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (model_id,channel_id)
);
