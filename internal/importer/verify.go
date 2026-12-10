package importer

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
)

// VerifyResult 是导入后的对拍结果，用于判断数据是否完整落地。
type VerifyResult struct {
	ConversationID  string
	RowsInDB        int64
	SumMessageCount int64
	NonNullSentAt   int64
	EmptyContent    int64
	EmptyRaw        int64
	DuplicateMsgIDs int64
	TotalRowsAll    int64
	FTSRows         int64
	FirstSentAt     string
	LastSentAt      string
	ByType          map[string]int64
}

// Verify 从库里重新统计，与导入时记录的 Report 交叉校验。
func Verify(ctx context.Context, db *sql.DB, convID string) (*VerifyResult, error) {
	v := &VerifyResult{ConversationID: convID, ByType: map[string]int64{}}

	var first, last sql.NullString
	err := db.QueryRowContext(ctx, `
SELECT COUNT(*),
       COALESCE(COUNT(sent_at), 0),
       COALESCE(SUM(CASE WHEN content_text IS NULL OR content_text = '' THEN 1 ELSE 0 END), 0),
       COALESCE(SUM(CASE WHEN raw IS NULL OR raw = '' THEN 1 ELSE 0 END), 0),
       MIN(sent_at), MAX(sent_at)
FROM chat_message WHERE conversation_id = ?`, convID).
		Scan(&v.RowsInDB, &v.NonNullSentAt, &v.EmptyContent, &v.EmptyRaw, &first, &last)
	if err != nil {
		return nil, fmt.Errorf("统计消息表失败: %w", err)
	}
	v.FirstSentAt, v.LastSentAt = first.String, last.String

	if err := db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(message_count), 0) FROM conversation WHERE id = ?`, convID).
		Scan(&v.SumMessageCount); err != nil {
		return nil, fmt.Errorf("读取会话聚合字段失败: %w", err)
	}

	rows, err := db.QueryContext(ctx,
		`SELECT msg_type, COUNT(*) FROM chat_message WHERE conversation_id = ? GROUP BY msg_type`, convID)
	if err != nil {
		return nil, fmt.Errorf("统计消息类型失败: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		var c int64
		if err := rows.Scan(&t, &c); err != nil {
			return nil, err
		}
		v.ByType[t] = c
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM (
    SELECT msg_id FROM chat_message GROUP BY msg_id HAVING COUNT(*) > 1
)`).Scan(&v.DuplicateMsgIDs); err != nil {
		return nil, fmt.Errorf("检查重复 msg_id 失败: %w", err)
	}

	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_message`).Scan(&v.TotalRowsAll); err != nil {
		return nil, fmt.Errorf("统计全表行数失败: %w", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM msg_fts`).Scan(&v.FTSRows); err != nil {
		return nil, fmt.Errorf("统计 FTS 索引行数失败: %w", err)
	}
	return v, nil
}

// Problems 列出对拍未通过项，空切片表示全部通过。
// fileRows 是导入时从文件读到的行数。
func (v *VerifyResult) Problems(fileRows int64) []string {
	var issues []string

	if fileRows != v.RowsInDB {
		issues = append(issues, fmt.Sprintf("文件行数 %d ≠ 表行数 %d", fileRows, v.RowsInDB))
	}
	if v.SumMessageCount != v.RowsInDB {
		issues = append(issues, fmt.Sprintf("SUM(message_count)=%d ≠ 表行数 %d", v.SumMessageCount, v.RowsInDB))
	}
	if v.NonNullSentAt != v.RowsInDB {
		issues = append(issues, fmt.Sprintf("sent_at 非空数 %d ≠ 表行数 %d", v.NonNullSentAt, v.RowsInDB))
	}
	if v.FTSRows != v.TotalRowsAll {
		issues = append(issues, fmt.Sprintf("FTS 索引行数 %d ≠ 全表行数 %d（索引未同步）", v.FTSRows, v.TotalRowsAll))
	}
	if v.DuplicateMsgIDs != 0 {
		issues = append(issues, fmt.Sprintf("存在 %d 个重复 msg_id", v.DuplicateMsgIDs))
	}
	if v.EmptyRaw != 0 {
		issues = append(issues, fmt.Sprintf("存在 %d 行 raw 为空（兜底数据缺失）", v.EmptyRaw))
	}
	return issues
}

// TypeSummary 返回按数量降序的类型分布，便于打印。
func (v *VerifyResult) TypeSummary() []string {
	keys := make([]string, 0, len(v.ByType))
	for k := range v.ByType {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if v.ByType[keys[i]] == v.ByType[keys[j]] {
			return keys[i] < keys[j]
		}
		return v.ByType[keys[i]] > v.ByType[keys[j]]
	})
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, fmt.Sprintf("%s=%d", k, v.ByType[k]))
	}
	return out
}
