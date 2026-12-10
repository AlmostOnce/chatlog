package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Options struct {
	DB         *sql.DB
	Input      string // 导出文件（*.json）或含 manifest.json 的导出目录
	DryRun     bool   // 只解析、只统计，不写库
	SampleSize int    // DryRun 时返回的样本条数
}

// Report 是一次导入的可审计记录。
type Report struct {
	Source         string
	ConversationID string
	OwnerUIN       string
	PeerUIN        string
	DisplayName    string
	FileRows       int64
	Inserted       int64
	Duplicates     int64
	ByType         map[string]int64
	SelfCount      int64
	SystemCount    int64
	RecalledCount  int64
	EmptyTextCount int64
	FirstSentAt    string
	LastSentAt     string
	Samples        []string
	Elapsed        time.Duration
}

const upsertConversationSQL = `
INSERT INTO conversation (id, owner_uin, peer_uin, type, display_name, remark, source_path)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET
    type        = excluded.type,
    display_name = excluded.display_name,
    remark      = excluded.remark,
    source_path = excluded.source_path,
    updated_at  = CURRENT_TIMESTAMP`

const insertMessageSQL = `
INSERT INTO chat_message (
    msg_id, conversation_id, seq, sent_at,
    sender_uin, sender_uid, sender_name, sender_nickname, sender_remark,
    is_self, msg_type,
    content_text, content_html, elements, resources, mentions,
    recalled, is_system, raw
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (msg_id) DO NOTHING`

// Run 执行导入。整批在单个事务内完成：中途失败则整体回滚，重跑安全。
func Run(ctx context.Context, opt Options) (*Report, error) {
	rep := &Report{ByType: map[string]int64{}}
	started := time.Now()
	defer func() { rep.Elapsed = time.Since(started) }()

	exp, err := openExport(opt.Input)
	if err != nil {
		return nil, err
	}

	owner := pickString(exp.ChatInfo, "selfUin", "self_uin", "selfQQ", "selfUinNumber")
	peer := pickString(exp.ChatInfo, "peerUin", "peer_uin", "peerQQ", "targetUin", "uin")
	nickname := pickString(exp.ChatInfo, "remark", "name", "peerName", "title", "displayName")
	convType := pickString(exp.ChatInfo, "type", "chatType")

	if owner == "" || peer == "" {
		return nil, fmt.Errorf("chatInfo 缺少 selfUin 或 peerUin，无法确定会话身份（拿到的是: %v）", sortedKeys(exp.ChatInfo))
	}
	if convType == "" {
		convType = "private"
	}

	rep.Source = exp.Source
	rep.OwnerUIN = owner
	rep.PeerUIN = peer
	rep.DisplayName = nickname
	rep.ConversationID = conversationID(owner, peer)

	var tx *sql.Tx
	if !opt.DryRun {
		tx, err = opt.DB.BeginTx(ctx, nil)
		if err != nil {
			return nil, fmt.Errorf("开启事务失败: %w", err)
		}
		defer func() {
			if tx != nil {
				_ = tx.Rollback() // 已提交后 Rollback 返回 ErrTxDone，忽略即可
			}
		}()

		if _, err := tx.ExecContext(ctx, upsertConversationSQL,
			rep.ConversationID, owner, peer, convType, nullIfBlank(nickname), nullIfBlank(nickname), exp.Source,
		); err != nil {
			return nil, fmt.Errorf("写入会话失败: %w", err)
		}
	}

	stmt, err := prepareInserter(ctx, tx)
	if err != nil {
		return nil, err
	}
	if stmt != nil {
		defer stmt.Close()
	}

	lineNo := int64(0)
	err = exp.stream(func(rawBytes json.RawMessage) error {
		lineNo++
		r, err := toRow(rawBytes, owner)
		if err != nil {
			return fmt.Errorf("第 %d 条消息: %w", lineNo, err)
		}

		rep.FileRows++
		rep.ByType[r.MsgType]++
		if r.IsSelf {
			rep.SelfCount++
		}
		if r.IsSystem {
			rep.SystemCount++
		}
		if r.Recalled {
			rep.RecalledCount++
		}
		if !r.ContentText.Valid {
			rep.EmptyTextCount++
		}
		if rep.FirstSentAt == "" || r.SentAt < rep.FirstSentAt {
			rep.FirstSentAt = r.SentAt
		}
		if rep.LastSentAt == "" || r.SentAt > rep.LastSentAt {
			rep.LastSentAt = r.SentAt
		}

		if opt.DryRun {
			if len(rep.Samples) < opt.SampleSize {
				rep.Samples = append(rep.Samples, describe(r))
			}
			return nil
		}

		res, err := stmt.ExecContext(ctx,
			r.MsgID, rep.ConversationID, r.Seq, r.SentAt,
			r.SenderUIN, r.SenderUID, r.SenderName, r.SenderNickname, r.SenderRemark,
			boolToInt(r.IsSelf), r.MsgType,
			r.ContentText, r.ContentHTML, r.Elements, r.Resources, r.Mentions,
			boolToInt(r.Recalled), boolToInt(r.IsSystem), r.Raw,
		)
		if err != nil {
			return fmt.Errorf("第 %d 条消息写库失败: %w", lineNo, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			rep.Duplicates++
		} else {
			rep.Inserted++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if opt.DryRun {
		return rep, nil
	}

	if err := refreshAggregates(ctx, tx, rep.ConversationID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("提交事务失败: %w", err)
	}
	tx = nil

	// 大批量写入后合并 FTS 索引段，减小体积并提升检索速度。失败不影响数据正确性。
	if _, err := opt.DB.ExecContext(ctx, `INSERT INTO msg_fts(msg_fts) VALUES('optimize')`); err != nil {
		rep.Samples = append(rep.Samples, fmt.Sprintf("[提示] FTS 索引合并跳过: %v", err))
	}

	return rep, nil
}

func prepareInserter(ctx context.Context, tx *sql.Tx) (*sql.Stmt, error) {
	if tx == nil {
		return nil, nil
	}
	stmt, err := tx.PrepareContext(ctx, insertMessageSQL)
	if err != nil {
		return nil, fmt.Errorf("准备插入语句失败: %w", err)
	}
	return stmt, nil
}

// refreshAggregates 用表内实际数据回填会话聚合字段，而不是依赖文件统计。
// 这样幂等重跑、跳过重复行之后，message_count 仍然准确。
func refreshAggregates(ctx context.Context, tx *sql.Tx, convID string) error {
	const sqlUpdate = `
UPDATE conversation SET
    message_count = (SELECT COUNT(*) FROM chat_message WHERE conversation_id = ?),
    first_msg_at  = (SELECT MIN(sent_at) FROM chat_message WHERE conversation_id = ?),
    last_msg_at   = (SELECT MAX(sent_at) FROM chat_message WHERE conversation_id = ?),
    updated_at    = CURRENT_TIMESTAMP
WHERE id = ?`
	if _, err := tx.ExecContext(ctx, sqlUpdate, convID, convID, convID, convID); err != nil {
		return fmt.Errorf("回填会话聚合字段失败: %w", err)
	}
	return nil
}

func conversationID(owner, peer string) string {
	switch {
	case owner != "" && peer != "":
		return "qq:" + owner + "-" + peer
	case peer != "":
		return "qq:" + peer
	default:
		return "qq:default"
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func describe(r row) string {
	text := "(无文本)"
	if r.ContentText.Valid {
		text = truncate(r.ContentText.String, 40)
	}
	sender := "?"
	if r.SenderName.Valid {
		sender = r.SenderName.String
	}
	return fmt.Sprintf("%s | %-8s | %s | %s", r.SentAt, r.MsgType, sender, text)
}

func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

// pickString 从 chatInfo 这类键名不确定的对象里取值，先精确匹配再大小写不敏感兜底。
func pickString(m map[string]any, keys ...string) string {
	if len(m) == 0 {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s := scalarString(v); s != "" {
				return s
			}
		}
	}
	lower := make(map[string]string, len(m))
	for k, v := range m {
		if s := scalarString(v); s != "" {
			lower[strings.ToLower(k)] = s
		}
	}
	for _, k := range keys {
		if s, ok := lower[strings.ToLower(k)]; ok {
			return s
		}
	}
	return ""
}

func scalarString(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return t.String()
	case float64:
		return strconv.FormatInt(int64(t), 10)
	case int64:
		return strconv.FormatInt(t, 10)
	default:
		return ""
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
