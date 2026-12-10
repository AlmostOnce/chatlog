// 仅用于验证：门禁 E2（FTS5 trigram 建表 + 中文检索双路径）。
// 灌入 5 条假消息后分别用 2 字、3 字、英文关键词检索，验证索引分支是否正确。
// 验证完可删除整个 cmd/seedtest 目录。
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log"

	"chatlog/internal/store"
)

type seed struct {
	msgID  string
	sentAt string
	sender string
	text   string
}

func main() {
	dbPath := flag.String("db", "./data/chatlog.db", "SQLite 数据库路径")
	flag.Parse()

	db, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	if err := store.Init(ctx, db); err != nil {
		log.Fatalf("初始化 schema 失败: %v", err)
	}

	rows := []seed{
		{"seed-0001", "2024-05-01T12:00:00.000Z", "我", "今天中午吃什么"},
		{"seed-0002", "2024-05-01T12:01:00.000Z", "牢妹", "要不吃饭吧"},
		{"seed-0003", "2024-05-01T12:02:00.000Z", "我", "吃什么饭，吃面"},
		{"seed-0004", "2024-05-01T12:03:00.000Z", "牢妹", "那就吃饭，别争了"},
		{"seed-0005", "2024-05-01T12:04:00.000Z", "我", "the quick brown fox"},
	}

	if err := insertAll(ctx, db, rows); err != nil {
		log.Fatalf("写入测试数据失败: %v", err)
	}

	for _, kw := range []string{"吃饭", "吃什么", "brown", "不存在的词"} {
		hits, err := store.Search(ctx, db, kw, 20)
		if err != nil {
			log.Fatalf("检索 %q 失败: %v", kw, err)
		}
		path := "LIKE 回退"
		if len([]rune(kw)) >= 3 {
			path = "FTS5 trigram"
		}
		fmt.Printf("关键词 %-12q 路径 %-12s 命中 %d 条\n", kw, path, len(hits))
		for _, h := range hits {
			fmt.Printf("    · %s [%s] %s\n", h.SentAt, h.SenderName, h.Matched)
		}
	}

	var total int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_message`).Scan(&total); err != nil {
		log.Fatalf("统计失败: %v", err)
	}
	fmt.Printf("\nchat_message 总行数: %d\n", total)
}

func insertAll(ctx context.Context, db *sql.DB, rows []seed) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	const upsertConv = `
INSERT INTO conversation (id, type, display_name, message_count, first_msg_at, last_msg_at)
VALUES (?, 'private', '测试会话', ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
    message_count = excluded.message_count,
    first_msg_at  = excluded.first_msg_at,
    last_msg_at   = excluded.last_msg_at`

	first, last := rows[0].sentAt, rows[len(rows)-1].sentAt
	if _, err := tx.ExecContext(ctx, upsertConv, "test-conv-001", len(rows), first, last); err != nil {
		return err
	}

	const insertMsg = `
INSERT OR IGNORE INTO chat_message
    (msg_id, conversation_id, seq, sent_at, sender_name, is_self, msg_type, content_text, raw)
VALUES (?, 'test-conv-001', ?, ?, ?, ?, 'text', ?, ?)`

	for i, r := range rows {
		raw := fmt.Sprintf(`{"id":%q,"sender":{"name":%q},"type":"text","content":{"text":%q}}`, r.msgID, r.sender, r.text)
		isSelf := 0
		if r.sender == "我" {
			isSelf = 1
		}
		if _, err := tx.ExecContext(ctx, insertMsg, r.msgID, i+1, r.sentAt, r.sender, isSelf, r.text, raw); err != nil {
			return err
		}
	}
	return tx.Commit()
}
