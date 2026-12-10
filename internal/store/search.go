package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"unicode/utf8"
)

// 检索走两条路径：>=3 字符用 FTS5 trigram 索引，1-2 字符回退 LIKE 扫描。
// 这个分支不能省，否则用户搜「吃饭」会得到空结果。

type MessageHit struct {
	ID             int64  `json:"id"`
	MsgID          string `json:"msg_id"`
	ConversationID string `json:"conversation_id"`
	SentAt         string `json:"sent_at"`
	SenderName     string `json:"sender_name"`
	ContentText    string `json:"content_text"`
	Matched        string `json:"matched"`
}

const sqlSearchFTS = `
SELECT m.id, m.msg_id, m.conversation_id, m.sent_at,
       COALESCE(m.sender_name, ''), COALESCE(m.content_text, ''),
       snippet(msg_fts, 0, '<<', '>>', '…', 16)
FROM msg_fts f
JOIN chat_message m ON m.id = f.rowid
WHERE msg_fts MATCH ?
ORDER BY m.sent_at DESC, m.id DESC
LIMIT ?`

const sqlSearchLike = `
SELECT m.id, m.msg_id, m.conversation_id, m.sent_at,
       COALESCE(m.sender_name, ''), COALESCE(m.content_text, ''),
       ''
FROM chat_message m
WHERE m.content_text LIKE ? ESCAPE '\'
ORDER BY m.sent_at DESC, m.id DESC
LIMIT ?`

func Search(ctx context.Context, db *sql.DB, keyword string, limit int) ([]MessageHit, error) {
	q := strings.TrimSpace(keyword)
	if q == "" {
		return nil, fmt.Errorf("搜索词不能为空")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	if utf8.RuneCountInString(q) >= 3 {
		return scanHits(db.QueryContext(ctx, sqlSearchFTS, ftsPhrase(q), limit))
	}
	return scanHits(db.QueryContext(ctx, sqlSearchLike, "%"+escapeLike(q)+"%", limit))
}

func scanHits(rows *sql.Rows, err error) ([]MessageHit, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	hits := make([]MessageHit, 0, 32)
	for rows.Next() {
		var h MessageHit
		if err := rows.Scan(&h.ID, &h.MsgID, &h.ConversationID, &h.SentAt,
			&h.SenderName, &h.ContentText, &h.Matched); err != nil {
			return nil, err
		}
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

// ftsPhrase 把用户输入包成 FTS5 短语，避免 & | NEAR * 被当作语法。
func ftsPhrase(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
