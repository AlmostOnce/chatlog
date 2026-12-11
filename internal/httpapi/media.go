package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"chatlog/internal/store"
	"chatlog/internal/thumb"
)

const thumbMaxEdge = 320

// 超过这个体积的原图不生成缩略图：解码一张 40MP 的图要 ~160MB 峰值内存，
// 在手机上足以触发 OOM，宁可直接返回原图让客户端自己处理。
const thumbSourceMaxBytes = 20 << 20

var errNoMediaRoot = errors.New("媒体根目录未配置（启动时加 -media-root）")

// resolveMediaFile 把导出清单里的相对路径解析成磁盘上的真实文件。
//
// 防御目录穿越：无论把相对路径换成什么样子，最终路径都必须落在 mediaRoot 之内，
// 否则一个 "../../../data/chatlog.db" 就能通过图片接口把整个数据库读走。
func (s *Server) resolveMediaFile(rel string) (string, bool) {
	if s.mediaRoot == "" {
		return "", false
	}
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", false
	}
	root, err := filepath.Abs(s.mediaRoot)
	if err != nil {
		return "", false
	}
	rel = filepath.FromSlash(rel)

	// 三种候选按顺序尝试：原样、只取文件名、绝对路径（仅当位于 root 内）。
	// 真实导出的 path 可能是 "resources/1.jpg"，也可能是 "D:/export/resources/1.jpg"，
	// 还可能是导出机器上的 "/Users/me/export/..."，全部映射到本机 mediaRoot 下。
	cands := []string{
		filepath.Join(root, rel),
		filepath.Join(root, filepath.Base(rel)),
	}
	if filepath.IsAbs(rel) {
		cands = append(cands, rel)
	}

	for _, c := range cands {
		full := filepath.Clean(c)
		if !underRoot(root, full) {
			continue
		}
		if st, err := os.Stat(full); err == nil && !st.IsDir() {
			return full, true
		}
	}
	return "", false
}

func underRoot(root, full string) bool {
	rel, err := filepath.Rel(root, full)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// handleMedia 直接吐出文件字节，不是 JSON。
// 视频拖动进度条依赖 Range，http.ServeContent 已完整实现 206 / If-Range。
func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "消息 id 必须是正整数"})
		return
	}
	idx, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || idx < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "媒体下标必须是非负整数"})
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
	if idx >= len(items) {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": fmt.Sprintf("该消息只有 %d 个媒体项", len(items)),
		})
		return
	}
	it := items[idx]
	if it.External {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": "这是 http(s) 外链资源，服务端不做代理",
			"url":   it.Path,
		})
		return
	}

	full, ok := s.resolveMediaFile(it.Path)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": "媒体文件不在磁盘上",
			"path":  it.Path,
			"hint":  errNoMediaRoot.Error(),
		})
		return
	}

	if r.URL.Query().Get("thumb") == "1" && it.Kind == "image" {
		if tp, ok := s.thumbFile(full); ok {
			serveDiskFile(w, r, tp, "image/jpeg")
			return
		}
		// 解码失败（HEIC、损坏文件、超大图）时静默回退原图，不报错：
		// 用户要的是看到图，不是看到一条错误提示。
	}
	serveDiskFile(w, r, full, mimeFromPath(it.Path))
}

// thumbFile 惰性生成缩略图并缓存到 thumbDir。
// 缓存键含原文件大小与 mtime：数据不可变，所以同一张图只会生成一次。
func (s *Server) thumbFile(src string) (string, bool) {
	if s.thumbDir == "" {
		return "", false
	}
	st, err := os.Stat(src)
	if err != nil || st.IsDir() || st.Size() > thumbSourceMaxBytes {
		return "", false
	}

	sum := sha256.Sum256([]byte(src))
	key := fmt.Sprintf("%s-%d-%d.jpg", hex.EncodeToString(sum[:8]), st.Size(), st.ModTime().Unix())
	dst := filepath.Join(s.thumbDir, key)
	if _, err := os.Stat(dst); err == nil {
		return dst, true
	}

	if err := os.MkdirAll(s.thumbDir, 0o755); err != nil {
		log.Printf("创建缩略图目录失败: %v", err)
		return "", false
	}

	in, err := os.Open(src)
	if err != nil {
		return "", false
	}
	defer in.Close()

	// 先写临时文件再 rename：并发生成同一张图时不会读到写了一半的 JPEG
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		log.Printf("创建缩略图失败: %v", err)
		return "", false
	}
	width, height, genErr := thumb.Generate(in, out, thumbMaxEdge)
	closeErr := out.Close()
	if genErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		if genErr != nil {
			log.Printf("生成缩略图失败（回退原图）: %s: %v", filepath.Base(src), genErr)
		}
		return "", false
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		log.Printf("落盘缩略图失败: %v", err)
		return "", false
	}
	log.Printf("缩略图 %dx%d: %s", width, height, key)
	return dst, true
}

// serveDiskFile 统一设置强缓存头后交给 ServeContent 处理 Range / 条件请求。
// 数据永不变化，所以 max-age 直接给一年，客户端不必再回源校验。
func serveDiskFile(w http.ResponseWriter, r *http.Request, full, mimeType string) {
	f, err := os.Open(full)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "文件打不开: " + err.Error()})
		return
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || st.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "不是可读取的文件"})
		return
	}

	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", fmt.Sprintf("%q", fmt.Sprintf("%x-%x", st.Size(), st.ModTime().UnixNano())))

	http.ServeContent(w, r, filepath.Base(full), st.ModTime(), f)
}
