-- sqlc 的 schema 输入：只放普通表与索引。
-- FTS5 虚拟表与触发器放在 schema_fts.sql，仅由程序启动时执行，
-- 因为 sqlc 的 SQLite 解析器不支持 CREATE VIRTUAL TABLE。

CREATE TABLE IF NOT EXISTS conversation (
    id            TEXT PRIMARY KEY,
    type          TEXT    NOT NULL,
    display_name  TEXT,
    remark        TEXT,
    message_count INTEGER NOT NULL DEFAULT 0,
    first_msg_at  TEXT,
    last_msg_at   TEXT,
    created_at    TEXT    NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TEXT    NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS chat_message (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    msg_id          TEXT    NOT NULL UNIQUE,
    conversation_id TEXT    NOT NULL REFERENCES conversation (id) ON DELETE CASCADE,
    seq             INTEGER,
    sent_at         TEXT    NOT NULL,
    sender_id       TEXT,
    sender_name     TEXT,
    direction       INTEGER NOT NULL DEFAULT 0,
    msg_type        INTEGER NOT NULL,
    content_text    TEXT,
    resources       TEXT,
    raw             TEXT    NOT NULL,
    imported_at     TEXT    NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_msg_conv_time ON chat_message (conversation_id, sent_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_msg_time ON chat_message (sent_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_msg_sender ON chat_message (sender_id, sent_at DESC);
CREATE INDEX IF NOT EXISTS idx_msg_type ON chat_message (msg_type, sent_at DESC);
CREATE INDEX IF NOT EXISTS idx_conv_last ON conversation (last_msg_at DESC);
