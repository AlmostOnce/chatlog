-- 会话列表：带每个会话的最后一条消息（替代 PostgreSQL 的 LATERAL）
-- name: ListConversations :many
SELECT
    c.id,
    c.type,
    COALESCE(c.display_name, '') AS display_name,
    COALESCE(c.remark, '')       AS remark,
    c.message_count,
    COALESCE(c.last_msg_at, '')  AS last_msg_at,
    COALESCE(m.content_text, '') AS last_content,
    COALESCE(m.sender_name, '')  AS last_sender
FROM conversation c
LEFT JOIN (
    SELECT
        conversation_id,
        content_text,
        sender_name,
        ROW_NUMBER() OVER (PARTITION BY conversation_id ORDER BY sent_at DESC, id DESC) AS rn
    FROM chat_message
) m ON m.conversation_id = c.id AND m.rn = 1
ORDER BY c.last_msg_at DESC
LIMIT sqlc.arg(lim);

-- 消息列表：keyset 游标翻页。
-- 首屏把游标置为 sent_at='9999-12-31T23:59:59.999Z'、cursor_id=9223372036854775807。
-- name: ListMessages :many
SELECT
    id,
    msg_id,
    conversation_id,
    sent_at,
    COALESCE(sender_name, '')  AS sender_name,
    is_self,
    msg_type,
    recalled,
    COALESCE(content_text, '') AS content_text,
    COALESCE(content_html, '') AS content_html,
    COALESCE(resources, '')    AS resources
FROM chat_message
WHERE conversation_id = sqlc.arg(conversation_id)
  AND (sent_at, id) < (sqlc.arg(cursor_time), sqlc.arg(cursor_id))
ORDER BY sent_at DESC, id DESC
LIMIT sqlc.arg(lim);

-- 上下文：命中点之前 n 条
-- name: MessagesBefore :many
SELECT
    id,
    msg_id,
    sent_at,
    COALESCE(sender_name, '')  AS sender_name,
    is_self,
    COALESCE(content_text, '') AS content_text,
    msg_type
FROM chat_message
WHERE conversation_id = sqlc.arg(conversation_id)
  AND (sent_at, id) <= (sqlc.arg(at_time), sqlc.arg(at_id))
ORDER BY sent_at DESC, id DESC
LIMIT sqlc.arg(lim);

-- 上下文：命中点之后 n 条
-- name: MessagesAfter :many
SELECT
    id,
    msg_id,
    sent_at,
    COALESCE(sender_name, '')  AS sender_name,
    is_self,
    COALESCE(content_text, '') AS content_text,
    msg_type
FROM chat_message
WHERE conversation_id = sqlc.arg(conversation_id)
  AND (sent_at, id) > (sqlc.arg(at_time), sqlc.arg(at_id))
ORDER BY sent_at ASC, id ASC
LIMIT sqlc.arg(lim);

-- 统计
-- name: Stats :one
SELECT
    (SELECT COUNT(*) FROM conversation)                        AS conversations,
    (SELECT COUNT(*) FROM chat_message)                        AS messages,
    (SELECT COALESCE(MIN(sent_at), '') FROM chat_message)      AS first_at,
    (SELECT COALESCE(MAX(sent_at), '') FROM chat_message)      AS last_at;
