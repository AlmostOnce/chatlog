package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrNotFound 表示按主键查询的记录不存在，由接口层翻译成 404。
var ErrNotFound = errors.New("记录不存在")

// MessageDetail 是单条消息的完整视图，供「点开某个气泡」时按需拉取。
// 列表接口刻意不返回 content_html / elements / resources：真实导出里这些列
// 可达几十 KB 到上百 KB，一页 50 条会让 JSON 体积失控。
type MessageDetail struct {
	ID             int64
	MsgID          string
	ConversationID string
	SentAt         string
	SenderName     string
	IsSelf         bool
	MsgType        string
	Recalled       bool
	ContentText    string
	ContentHTML    string
	ElementsJSON   string
	ResourcesJSON  string
	MentionsJSON   string
}

const sqlMessageByID = `
SELECT id, msg_id, conversation_id, sent_at, COALESCE(sender_name, ''), is_self,
       msg_type, recalled, COALESCE(content_text, ''), COALESCE(content_html, ''),
       COALESCE(elements, ''), COALESCE(resources, ''), COALESCE(mentions, '')
FROM chat_message
WHERE id = ?`

// MessageByID 按内部自增主键取消息。对外 URL 里的 id 就是这个主键，
// 不用 msg_id：msg_id 是变长数字串，既不能比较大小也不适合放进路径。
func MessageByID(ctx context.Context, db *sql.DB, id int64) (*MessageDetail, error) {
	var m MessageDetail
	err := db.QueryRowContext(ctx, sqlMessageByID, id).Scan(
		&m.ID, &m.MsgID, &m.ConversationID, &m.SentAt, &m.SenderName, &m.IsSelf,
		&m.MsgType, &m.Recalled, &m.ContentText, &m.ContentHTML,
		&m.ElementsJSON, &m.ResourcesJSON, &m.MentionsJSON,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询消息 %d: %w", id, err)
	}
	return &m, nil
}
