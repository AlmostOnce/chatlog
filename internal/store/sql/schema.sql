-- sqlc 的 schema 输入：只放普通表与索引。
-- FTS5 虚拟表与触发器在 schema_fts.sql，仅由程序启动时执行
-- （sqlc 的 SQLite 解析器不支持 CREATE VIRTUAL TABLE）。
--
-- 列名与设计文档 §2.3「字段映射策略」逐条对齐；SQLite 无 jsonb，
-- 结构化字段统一以 JSON 文本存储，检索只走 content_text。
--
-- 关于中文注释：SQLite 不支持 COMMENT ON，本文件的 -- 注释是给人读的；
-- 机器可查询的数据字典在 schema_doc.sql（表 schema_doc），
-- 两边必须同步修改。

-- ── 表 conversation：一个会话一行（单聊为对方，群聊为群） ──────────────
CREATE TABLE IF NOT EXISTS conversation (
    id            TEXT PRIMARY KEY,                                   -- 会话主键，由 owner_uin + peer_uin 派生
    owner_uin     TEXT    NOT NULL DEFAULT '',                        -- 会话归属账号（导出者本人的 QQ 号）
    peer_uin      TEXT    NOT NULL DEFAULT '',                        -- 对方 QQ 号；群聊时为群号
    type          TEXT    NOT NULL DEFAULT 'private',                 -- 会话类型：private 单聊 / group 群聊
    display_name  TEXT,                                               -- 会话显示名（群名或对方昵称）
    remark        TEXT,                                               -- 备注名（我给对方设的备注，展示时优先于 display_name）
    message_count INTEGER NOT NULL DEFAULT 0,                         -- 已入库消息条数，导入后按表内实际行数回填
    first_msg_at  TEXT,                                               -- 最早一条消息时间，UTC ISO8601 毫秒
    last_msg_at   TEXT,                                               -- 最近一条消息时间，会话列表按此倒序
    source_path   TEXT,                                               -- 导出源目录或文件路径，仅用于溯源
    created_at    TEXT    NOT NULL DEFAULT CURRENT_TIMESTAMP,         -- 记录创建时间（本地时间）
    updated_at    TEXT    NOT NULL DEFAULT CURRENT_TIMESTAMP          -- 记录最后更新时间
);

-- ── 表 chat_message：一条消息一行，按会话与时间双向索引 ────────────────
CREATE TABLE IF NOT EXISTS chat_message (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,                -- 自增主键，仅内部使用；对外排序用 (sent_at, id)
    msg_id          TEXT    NOT NULL UNIQUE,                          -- 原始消息 ID，全局唯一，用于幂等去重
    conversation_id TEXT    NOT NULL REFERENCES conversation (id) ON DELETE CASCADE,  -- 所属会话，外键指向 conversation.id
    seq             INTEGER,                                          -- 会话内序号；缺失必须存 NULL（空串会令 IS NOT NULL 条件失效）
    sent_at         TEXT    NOT NULL,                                 -- 发送时间，UTC ISO8601 毫秒（.000Z），字典序即时间序
    sender_uin      TEXT,                                             -- 发送者 QQ 号
    sender_uid      TEXT,                                             -- 发送者 UID（新版协议字段）
    sender_name     TEXT,                                             -- 发送者原始名称
    sender_nickname TEXT,                                             -- 发送者群昵称
    sender_remark   TEXT,                                             -- 发送者备注名（我给他设的名字）
    is_self         INTEGER NOT NULL DEFAULT 0,                       -- 是否本人发送：1 是 / 0 否
    msg_type        TEXT    NOT NULL,                                 -- 消息类型 text/image/voice/video/file/system…，TEXT 便于扩展新类型
    content_text    TEXT,                                             -- 纯文本正文，检索只走这一列；图片等无文本消息为 NULL
    content_html    TEXT,                                             -- 富文本正文（表情、@、链接的原始 HTML）
    elements        TEXT,                                             -- 结构化元素数组（JSON），合并转发等复杂结构
    resources       TEXT,                                             -- 资源清单数组（JSON），图片/语音/视频/文件的元数据
    mentions        TEXT,                                             -- @ 提及列表（JSON）
    recalled        INTEGER NOT NULL DEFAULT 0,                       -- 是否已撤回：1 是 / 0 否
    is_system       INTEGER NOT NULL DEFAULT 0,                       -- 是否系统消息：1 是 / 0 否
    raw             TEXT    NOT NULL,                                 -- 原始 JSON 行逐字节保留，字段解析出错时可据此重建
    imported_at     TEXT    NOT NULL DEFAULT CURRENT_TIMESTAMP        -- 入库时间
);

CREATE INDEX IF NOT EXISTS idx_msg_conv_time ON chat_message (conversation_id, sent_at DESC, id DESC);  -- 会话内翻页主索引（keyset）
CREATE INDEX IF NOT EXISTS idx_msg_time ON chat_message (sent_at DESC, id DESC);                        -- 全局按时间浏览
CREATE INDEX IF NOT EXISTS idx_msg_sender ON chat_message (sender_uin, sent_at DESC);                   -- 「某人说过什么」
CREATE INDEX IF NOT EXISTS idx_msg_type ON chat_message (msg_type, sent_at DESC);                       -- 全局按消息类型过滤

-- 会话内按类型过滤（如「只看这个会话的图片」）。
-- 分页与 COUNT(*) 都能全走索引：20 万行实测 COUNT 从 45.6ms 降到 0.007ms。
-- 刻意不建 json_extract(resources,'$[0].type') 表达式索引：它只索引数组首元素，
-- 混合资源消息（[{"type":"video"},{"type":"image"}]）会被漏检，实测漏 1/9944。
CREATE INDEX IF NOT EXISTS idx_msg_conv_type
    ON chat_message (conversation_id, msg_type, sent_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_conv_last ON conversation (last_msg_at DESC);  -- 会话列表按最近消息排序
