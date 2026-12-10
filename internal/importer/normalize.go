package importer

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// isoMillis 是落库统一时间格式：UTC、毫秒、带 Z。
// 该格式的字典序与时间序一致，检索排序与游标比较都依赖这一点。
const isoMillis = "2006-01-02T15:04:05.000Z"

// rawMessage 对应导出文件中的一行/一条消息（文档 §2.1）。
type rawMessage struct {
	ID        flexString `json:"id"`
	Seq       flexString `json:"seq"`
	Timestamp flexInt64  `json:"timestamp"`
	Time      string     `json:"time"`
	Sender    struct {
		UID      string `json:"uid"`
		UIN      string `json:"uin"`
		Name     string `json:"name"`
		Nickname string `json:"nickname"`
		Remark   string `json:"remark"`
	} `json:"sender"`
	Type    string `json:"type"`
	Content struct {
		Text      string          `json:"text"`
		HTML      string          `json:"html"`
		Elements  json.RawMessage `json:"elements"`
		Resources json.RawMessage `json:"resources"`
		Mentions  json.RawMessage `json:"mentions"`
	} `json:"content"`
	Recalled bool `json:"recalled"`
	System   bool `json:"system"`
}

// flexString 兼容 seq 这类「可能是字符串、也可能是数字、也可能为空」的字段。
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = ""
		return nil
	}
	if s[0] == '"' {
		var out string
		if err := json.Unmarshal(b, &out); err != nil {
			return err
		}
		*f = flexString(out)
		return nil
	}
	*f = flexString(s)
	return nil
}

// flexInt64 兼容 timestamp 的整数与小数写法。
type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		*f = flexInt64(v)
		return nil
	}
	fv, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("timestamp 无法解析为数值: %q", s)
	}
	*f = flexInt64(int64(fv))
	return nil
}

// row 是落库前的中间形态，全部字段已归一化。
type row struct {
	MsgID          string
	Seq            sql.NullInt64
	SentAt         string
	SenderUIN      sql.NullString
	SenderUID      sql.NullString
	SenderName     sql.NullString
	SenderNickname sql.NullString
	SenderRemark   sql.NullString
	IsSelf         bool
	MsgType        string
	ContentText    sql.NullString
	ContentHTML    sql.NullString
	Elements       sql.NullString
	Resources      sql.NullString
	Mentions       sql.NullString
	Recalled       bool
	IsSystem       bool
	Raw            string
}

// toRow 把一行原始 JSON 归一化成入库结构。
// ownerUIN 来自 chatInfo.selfUin，用于判定 is_self。
func toRow(rawBytes []byte, ownerUIN string) (row, error) {
	var m rawMessage
	if err := json.Unmarshal(rawBytes, &m); err != nil {
		return row{}, fmt.Errorf("JSON 解析失败: %w", err)
	}
	if m.ID == "" {
		return row{}, fmt.Errorf("缺少 id 字段")
	}

	sentAt, err := resolveSentAt(m.Timestamp, m.Time)
	if err != nil {
		return row{}, err
	}

	r := row{
		MsgID:          string(m.ID),
		SentAt:         sentAt,
		SenderUIN:      nullIfBlank(m.Sender.UIN),
		SenderUID:      nullIfBlank(m.Sender.UID),
		SenderName:     nullIfBlank(firstNonBlank(m.Sender.Remark, m.Sender.Name)),
		SenderNickname: nullIfBlank(m.Sender.Nickname),
		SenderRemark:   nullIfBlank(m.Sender.Remark),
		IsSelf:         ownerUIN != "" && m.Sender.UIN == ownerUIN,
		MsgType:        msgType(m.Type),
		ContentText:    nullIfBlank(m.Content.Text),
		ContentHTML:    nullIfBlank(m.Content.HTML),
		Elements:       nullIfEmptyJSON(m.Content.Elements),
		Resources:      nullIfEmptyJSON(m.Content.Resources),
		Mentions:       nullIfEmptyJSON(m.Content.Mentions),
		Recalled:       m.Recalled,
		IsSystem:       m.System,
		Raw:            string(rawBytes),
	}

	if s := strings.TrimSpace(string(m.Seq)); s != "" {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return row{}, fmt.Errorf("seq 无法解析为整数: %q", s)
		}
		r.Seq = sql.NullInt64{Int64: v, Valid: true}
	}
	return r, nil
}

// resolveSentAt 优先用 timestamp（毫秒戳，UTC），缺失时退回 time 字符串。
func resolveSentAt(ts flexInt64, timeStr string) (string, error) {
	if ts > 0 {
		return time.UnixMilli(int64(ts)).UTC().Format(isoMillis), nil
	}
	if strings.TrimSpace(timeStr) == "" {
		return "", fmt.Errorf("timestamp 与 time 同时缺失")
	}
	t, err := time.Parse(time.RFC3339, timeStr)
	if err != nil {
		return "", fmt.Errorf("time 字段不是 RFC3339 格式: %q", timeStr)
	}
	return t.UTC().Format(isoMillis), nil
}

func msgType(t string) string {
	if s := strings.TrimSpace(t); s != "" {
		return s
	}
	return "unknown"
}

func nullIfBlank(s string) sql.NullString {
	s = strings.TrimSpace(s)
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

// nullIfEmptyJSON 把 null / 空串 / 空数组统一存为 NULL，
// 避免后续 WHERE xxx IS NOT NULL 被无意义的空数组干扰。
func nullIfEmptyJSON(b json.RawMessage) sql.NullString {
	s := strings.TrimSpace(string(b))
	switch s {
	case "", "null", "[]", "{}":
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func firstNonBlank(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
