package httpapi

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"chatlog/internal/store"
)

// Options 是服务的装配参数。
// MediaRoot 为空时媒体接口一律 404，但文本接口照常可用——手机端只导入文本、
// 媒体还没拷过去时，不该影响浏览。
type Options struct {
	Token     string
	MediaRoot string // 导出目录中资源文件所在根目录
	ThumbDir  string // 缩略图缓存目录；为空则关闭缩略图，直接返回原图
}

type Server struct {
	db        *sql.DB
	token     string
	mediaRoot string
	thumbDir  string
}

// New 装配路由。Go 1.22+ 的方法+路径模式由 ServeMux 原生支持，不需要第三方路由库。
func New(db *sql.DB, opts Options) http.Handler {
	s := &Server{db: db, token: opts.Token, mediaRoot: opts.MediaRoot, thumbDir: opts.ThumbDir}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/conversations", s.todo("会话列表"))
	mux.HandleFunc("GET /api/messages", s.todo("消息翻页"))
	mux.HandleFunc("GET /api/messages/{id}", s.handleMessage)
	// 检索挂两个路径：/api/search 是简写，/api/messages/search 与设计稿 §8.2
	// 的契约一致。ServeMux 里字面量段优先于 {id}，所以 search 不会被当成消息 id。
	mux.HandleFunc("GET /api/search", s.handleSearch)
	mux.HandleFunc("GET /api/messages/search", s.handleSearch)
	mux.HandleFunc("GET /api/context", s.todo("上下文"))
	mux.HandleFunc("GET /api/stats", s.todo("统计"))
	mux.HandleFunc("GET /api/media/{id}/{index}", s.handleMedia)

	return s.withAuth(mux)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.db.PingContext(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "down", "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	hits, err := store.Search(r.Context(), s.db, r.URL.Query().Get("q"), limit)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(hits), "items": hits})
}

func (s *Server) todo(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "尚未实现", "endpoint": name})
	}
}

// withAuth 用常量时间比较校验 Bearer token。token 为空时跳过（仅限本机调试）。
func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.token == "" || r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("写出 JSON 失败: %v", err)
	}
}
