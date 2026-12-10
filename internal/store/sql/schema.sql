-- sqlc 的 schema 输入：只放普通表与索引。
-- FTS5 虚拟表与触发器在 schema_fts.sql，仅由程序启动时执行
-- （sqlc 的 SQLite 解析器不支持 CREATE VIRTUAL TABLE）。
--
-- 列名与设计文档 §2.3「字段映射策略」逐条对齐；SQLite 无 jsonb，
-- 结构化字段统一以 JSON 文本存储，检索只走 content_text。

CREATE TABLE IF NOT EXISTS conversation (
    id            TEXT PRIMARY KEY,
    owner_uin     TEXT    NOT NULL DEFAULT '',
    peer_uin      TEXT    NOT NULL DEFAULT '',
    type          TEXT    NOT NULL DEFAULT 'private',
    display_name  TEXT,
    remark        TEXT,
    message_count INTEGER NOT NULL DEFAULT 0,
    first_msg_at  TEXT,
    last_msg_at   TEXT,
    source_path   TEXT,
    created_at    TEXT    NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at    TEXT    NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS chat_message (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    msg_id          TEXT    NOT NULL UNIQUE,
    conversation_id TEXT    NOT NULL REFERENCES conversation (id) ON DELETE CASCADE,
    seq             INTEGER,
    sent_at         TEXT    NOT NULL,
    sender_uin      TEXT,
    sender_uid      TEXT,
    sender_name     TEXT,
    sender_nickname TEXT,
    sender_remark   TEXT,
    is_self         INTEGER NOT NULL DEFAULT 0,
    msg_type        TEXT    NOT NULL,
    content_text    TEXT,
    content_html    TEXT,
    elements        TEXT,
    resources       TEXT,
    mentions        TEXT,
    recalled        INTEGER NOT NULL DEFAULT 0,
    is_system       INTEGER NOT NULL DEFAULT 0,
    raw             TEXT    NOT NULL,
    imported_at     TEXT    NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_msg_conv_time ON chat_message (conversation_id, sent_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_msg_time ON chat_message (sent_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_msg_sender ON chat_message (sender_uin, sent_at DESC);
CREATE INDEX IF NOT EXISTS idx_msg_type ON chat_message (msg_type, sent_at DESC);

-- 会话内按类型过滤（如「只看这个会话的图片」）。
-- 分页与 COUNT(*) 都能全走索引：20 万行实测 COUNT 从 45.6ms 降到 0.007ms。
-- 刻意不建 json_extract(resources,'$[0].type') 表达式索引：它只索引数组首元素，
-- 混合资源消息（[{"type":"video"},{"type":"image"}]）会被漏检，实测漏 1/9944。
CREATE INDEX IF NOT EXISTS idx_msg_conv_type
    ON chat_message (conversation_id, msg_type, sent_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_conv_last ON conversation (last_msg_at DESC);
