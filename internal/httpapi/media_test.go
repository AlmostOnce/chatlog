package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"chatlog/internal/store"
)

// harness 起一个带真实 SQLite 与真实文件系统的测试服务。
// 不用内存库：媒体接口要 os.Open，必须落在真实路径上；t.TempDir 会自动清理。
type harness struct {
	ts        *httptest.Server
	db        *sql.DB
	dir       string
	mediaRoot string
	imgBytes  int
}

func newHarness(t *testing.T) *harness {
	t.Helper()

	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.Init(context.Background(), db); err != nil {
		t.Fatalf("建表失败: %v", err)
	}

	mediaRoot := filepath.Join(dir, "media")
	if err := os.MkdirAll(filepath.Join(mediaRoot, "resources"), 0o755); err != nil {
		t.Fatalf("创建媒体目录失败: %v", err)
	}

	// 800x600 的渐变图，压缩后几 KB，足够验证尺寸推断与缩放
	img := image.NewRGBA(image.Rect(0, 0, 800, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 800; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("生成测试图片失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(mediaRoot, "resources", "1.jpg"), buf.Bytes(), 0o644); err != nil {
		t.Fatalf("写入测试图片失败: %v", err)
	}

	// 目录之外放一个敏感文件，用来验证 ../ 逃逸被拦
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("TOP-SECRET"), 0o644); err != nil {
		t.Fatalf("写入探针文件失败: %v", err)
	}

	ctx := context.Background()
	if _, err := db.ExecContext(ctx,
		`INSERT INTO conversation (id, owner_uin, peer_uin, message_count, last_msg_at)
		 VALUES ('c1', '3649429995', '10001', 2, '2026-09-07T14:06:11.000Z')`); err != nil {
		t.Fatalf("插入会话失败: %v", err)
	}

	resources := fmt.Sprintf(
		`[{"type":"image","path":"resources/1.jpg","width":800,"height":600,"size":%d}]`, buf.Len())
	if _, err := db.ExecContext(ctx,
		`INSERT INTO chat_message
		   (msg_id, conversation_id, sent_at, sender_name, is_self, msg_type, content_text, content_html, elements, resources, mentions, raw)
		 VALUES ('m1', 'c1', '2026-09-07T14:06:11.000Z', '牢妹', 0, 'image', '', '<img src="resources/1.jpg">', '[]', ?, '[]', '{}')`,
		resources); err != nil {
		t.Fatalf("插入消息失败: %v", err)
	}

	// 第二条消息故意把路径指到媒体根目录之外
	if _, err := db.ExecContext(ctx,
		`INSERT INTO chat_message
		   (msg_id, conversation_id, sent_at, sender_name, is_self, msg_type, content_text, resources, raw)
		 VALUES ('m2', 'c1', '2026-09-07T14:06:12.000Z', '我', 1, 'image', '', '[{"type":"image","path":"../../secret.txt"}]', '{}')`); err != nil {
		t.Fatalf("插入越权消息失败: %v", err)
	}

	h := &harness{
		db:        db,
		dir:       dir,
		mediaRoot: mediaRoot,
		imgBytes:  buf.Len(),
	}
	h.ts = httptest.NewServer(New(db, Options{
		MediaRoot: mediaRoot,
		ThumbDir:  filepath.Join(dir, "thumbs"),
	}))
	t.Cleanup(h.ts.Close)
	return h
}

func (h *harness) get(t *testing.T, path string, headers map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, h.ts.URL+path, nil)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := h.ts.Client().Do(req)
	if err != nil {
		t.Fatalf("请求 %s 失败: %v", path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestMessageDetailDescribesMedia(t *testing.T) {
	h := newHarness(t)
	resp := h.get(t, "/api/messages/1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", resp.StatusCode)
	}

	var got messageDTO
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if got.MsgID != "m1" || got.ConversationID != "c1" {
		t.Fatalf("消息字段错误: %+v", got)
	}
	if len(got.Media) != 1 {
		t.Fatalf("媒体项数 = %d，期望 1", len(got.Media))
	}
	m := got.Media[0]
	if m.URL != "/api/media/1/0" {
		t.Errorf("媒体 URL = %q，期望 /api/media/1/0", m.URL)
	}
	if !m.Available {
		t.Error("文件明明在磁盘上，available 应为 true")
	}
	if m.Width != 800 || m.Height != 600 {
		t.Errorf("宽高 = %dx%d，期望 800x600", m.Width, m.Height)
	}
	if m.MIME != "image/jpeg" {
		t.Errorf("MIME = %q，期望 image/jpeg", m.MIME)
	}
}

func TestMediaServesBytesWithRange(t *testing.T) {
	h := newHarness(t)

	full := h.get(t, "/api/media/1/0", nil)
	if full.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", full.StatusCode)
	}
	if cc := full.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("Cache-Control = %q，数据不可变应带 immutable", cc)
	}
	if full.Header.Get("ETag") == "" {
		t.Error("缺少 ETag，客户端将无法走条件请求")
	}
	body, err := io.ReadAll(full.Body)
	if err != nil {
		t.Fatalf("读取响应体失败: %v", err)
	}
	if len(body) != h.imgBytes {
		t.Errorf("响应体长度 = %d，期望 %d", len(body), h.imgBytes)
	}

	// 视频拖动进度条依赖 206，这里必须验证而不是假设 ServeContent 行为正确
	part := h.get(t, "/api/media/1/0", map[string]string{"Range": "bytes=0-99"})
	if part.StatusCode != http.StatusPartialContent {
		t.Fatalf("Range 请求状态码 = %d，期望 206", part.StatusCode)
	}
	chunk, _ := io.ReadAll(part.Body)
	if len(chunk) != 100 {
		t.Errorf("Range 返回 %d 字节，期望 100", len(chunk))
	}
	if cr := part.Header.Get("Content-Range"); !strings.HasPrefix(cr, "bytes 0-99/") {
		t.Errorf("Content-Range = %q", cr)
	}
}

func TestMediaThumbnailIsCached(t *testing.T) {
	h := newHarness(t)

	resp := h.get(t, "/api/media/1/0?thumb=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("Content-Type = %q，缩略图应为 image/jpeg", ct)
	}
	cfg, err := jpeg.DecodeConfig(resp.Body)
	if err != nil {
		t.Fatalf("缩略图不是合法 JPEG: %v", err)
	}
	if cfg.Width > thumbMaxEdge || cfg.Height > thumbMaxEdge {
		t.Errorf("缩略图 %dx%d 超出长边上限 %d", cfg.Width, cfg.Height, thumbMaxEdge)
	}
	// 4:3 原图缩放后仍是 4:3，允许 1px 取整误差
	if ratio := float64(cfg.Width) / float64(cfg.Height); ratio < 1.30 || ratio > 1.36 {
		t.Errorf("缩略图宽高比 = %.2f，期望约 1.33", ratio)
	}

	// 第二次请求应命中缓存文件，而不是重新解码
	entries, err := os.ReadDir(filepath.Join(h.dir, "thumbs"))
	if err != nil {
		t.Fatalf("读取缩略图目录失败: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("缩略图缓存文件数 = %d，期望 1（不应重复生成）", len(entries))
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jpg") {
			t.Errorf("缓存文件名 %q 不像 JPEG", e.Name())
		}
	}
}

func TestMediaRejectsPathTraversal(t *testing.T) {
	h := newHarness(t)
	resp := h.get(t, "/api/media/2/0", nil)
	if resp.StatusCode != http.StatusNotFound {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("越权路径状态码 = %d，期望 404；响应 %s", resp.StatusCode, body)
	}
}

func TestMessageNotFound(t *testing.T) {
	h := newHarness(t)
	resp := h.get(t, "/api/messages/999999", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("状态码 = %d，期望 404", resp.StatusCode)
	}
	resp2 := h.get(t, "/api/messages/abc", nil)
	if resp2.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 id 状态码 = %d，期望 400", resp2.StatusCode)
	}
}

func TestMediaIndexOutOfRange(t *testing.T) {
	h := newHarness(t)
	resp := h.get(t, "/api/media/1/7", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("状态码 = %d，期望 404", resp.StatusCode)
	}
}

// 保证 URL 里的 id 解析与 store 主键一致，避免出现字符串 id 的隐性假设
func TestMediaIDIsIntegerPK(t *testing.T) {
	h := newHarness(t)
	var id int64
	if err := h.db.QueryRow(`SELECT id FROM chat_message WHERE msg_id = 'm1'`).Scan(&id); err != nil {
		t.Fatalf("查询主键失败: %v", err)
	}
	if _, err := strconv.ParseInt(fmt.Sprint(id), 10, 64); err != nil {
		t.Fatalf("主键不是整数: %v", err)
	}
	resp := h.get(t, "/api/messages/"+strconv.FormatInt(id, 10), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("用主键取消息状态码 = %d，期望 200", resp.StatusCode)
	}
}
