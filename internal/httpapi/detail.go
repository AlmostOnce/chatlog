package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"chatlog/internal/store"
)

// mediaDTO 是返回给前端的单个媒体项。
//
// 只给 URL 和元信息，绝不内联 base64：base64 让传输体积涨 33%，
// 一页消息里几张原图就能把 JSON 撑到几十 MB，json.Encoder 在手机上会直接 OOM。
type mediaDTO struct {
	Index     int    `json:"index"`               // 在 resources 数组里的下标，拼 URL 用
	Kind      string `json:"kind"`                // image / video / voice / file
	URL       string `json:"url"`                 // 可空：本地缺失且非外部链接时为 ""
	MIME      string `json:"mime,omitempty"`      // 由扩展名推断，供前端选渲染方式
	Size      int64  `json:"size,omitempty"`      // 原文件字节数，前端用于占位提示
	Width     int    `json:"width,omitempty"`     // 图片原始宽，前端渲染前占位，避免滚动跳动
	Height    int    `json:"height,omitempty"`    // 图片原始高
	External  bool   `json:"external,omitempty"`  // 是 http(s) 外链，服务端不代理
	Available bool   `json:"available"`           // 文件确实在磁盘上，前端据此决定是否显示破图
}

type messageDTO struct {
	ID             int64      `json:"id"`
	MsgID          string     `json:"msg_id"`
	ConversationID string     `json:"conversation_id"`
	SentAt         string     `json:"sent_at"`
	SenderName     string     `json:"sender_name"`
	IsSelf         bool       `json:"is_self"`
	Type           string     `json:"type"`
	Recalled       bool       `json:"recalled"`
	Text           string     `json:"text"`
	HTML           string     `json:"html"`
	Elements       any        `json:"elements"`
	Mentions       any        `json:"mentions"`
	Media          []mediaDTO `json:"media"`
}

// mediaItem 是 resources 数组里一项的宽松解析结果。
//
// 真实 QCE 导出的字段名尚未确认（这就是导入器至今只有 -dry-run 能跑的原因），
// 所以这里按候选键名逐个尝试，而不是把某一版的猜测硬编码成结构体标签：
// 猜错一个字段名，整条消息的图片就全部丢失，且不会报错。
type mediaItem struct {
	Kind     string
	Path     string
	Width    int
	Height   int
	Size     int64
	External bool
}

var (
	keysPath   = []string{"path", "filePath", "localPath", "file", "localFile", "src"}
	keysKind   = []string{"type", "kind"}
	keysWidth  = []string{"width", "w"}
	keysHeight = []string{"height", "h"}
	keysSize   = []string{"size", "fileSize", "bytes"}
	keysURL    = []string{"url", "downloadUrl", "src"}
)

func parseResources(raw string) []mediaItem {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var arr []map[string]any
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		// 结构异常不影响文本阅读，媒体降级为空即可，不阻断整个详情响应
		return nil
	}
	out := make([]mediaItem, 0, len(arr))
	for _, m := range arr {
		it := mediaItem{
			Kind:   pickString(m, keysKind...),
			Path:   pickString(m, keysPath...),
			Width:  pickInt(m, keysWidth...),
			Height: pickInt(m, keysHeight...),
			Size:   int64(pickInt(m, keysSize...)),
		}
		if it.Path == "" {
			it.Path = pickString(m, keysURL...)
		}
		if strings.HasPrefix(it.Path, "http://") || strings.HasPrefix(it.Path, "https://") {
			it.External = true
		}
		if it.Kind == "" {
			it.Kind = kindFromPath(it.Path)
		}
		out = append(out, it)
	}
	return out
}

func pickString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	return ""
}

func pickInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			continue
		}
		switch n := v.(type) {
		case float64:
			return int(n)
		case string:
			if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
				return i
			}
		}
	}
	return 0
}

func kindFromPath(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".heic":
		return "image"
	case ".mp4", ".mov", ".mkv", ".webm", ".avi":
		return "video"
	case ".amr", ".silk", ".mp3", ".m4a", ".wav", ".aac", ".ogg":
		return "voice"
	default:
		return "file"
	}
}

func mimeFromPath(p string) string {
	ext := strings.ToLower(path.Ext(p))
	if ext == "" {
		return "application/octet-stream"
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	// 部分系统 mime 库没有这些映射，补齐聊天场景常见的几种
	switch ext {
	case ".silk", ".amr":
		return "audio/amr"
	case ".heic":
		return "image/heic"
	case ".webp":
		return "image/webp"
	case ".mkv":
		return "video/x-matroska"
	}
	return "application/octet-stream"
}

// rawOrNil 把数据库里的 JSON 文本还原成嵌入对象；非法 JSON 一律给 null，
// 避免客户端因为一段坏数据整页解析失败。
func rawOrNil(s string) any {
	s = strings.TrimSpace(s)
	if s == "" || !json.Valid([]byte(s)) {
		return nil
	}
	return json.RawMessage(s)
}

// handleMessage 返回单条消息的完整内容（含 html、结构化元素、媒体清单）。
func (s *Server) handleMessage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "消息 id 必须是正整数"})
		return
	}

	m, err := store.MessageByID(r.Context(), s.db, id)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "消息不存在"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	items := parseResources(m.ResourcesJSON)
	media := make([]mediaDTO, 0, len(items))
	for i, it := range items {
		d := mediaDTO{
			Index:    i,
			Kind:     it.Kind,
			MIME:     mimeFromPath(it.Path),
			Size:     it.Size,
			Width:    it.Width,
			Height:   it.Height,
			External: it.External,
		}
		if it.External {
			d.URL = it.Path
			d.Available = true
		} else if _, ok := s.resolveMediaFile(it.Path); ok {
			d.URL = fmt.Sprintf("/api/media/%d/%d", m.ID, i)
			d.Available = true
		}
		media = append(media, d)
	}

	writeJSON(w, http.StatusOK, messageDTO{
		ID:             m.ID,
		MsgID:          m.MsgID,
		ConversationID: m.ConversationID,
		SentAt:         m.SentAt,
		SenderName:     m.SenderName,
		IsSelf:         m.IsSelf,
		Type:           m.MsgType,
		Recalled:       m.Recalled,
		Text:           m.ContentText,
		HTML:           m.ContentHTML,
		Elements:       rawOrNil(m.ElementsJSON),
		Mentions:       rawOrNil(m.MentionsJSON),
		Media:          media,
	})
}
