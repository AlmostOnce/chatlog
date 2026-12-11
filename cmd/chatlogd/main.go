package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"chatlog/internal/httpapi"
	"chatlog/internal/store"
)

func main() {
	var (
		dbPath   = flag.String("db", "./data/chatlog.db", "SQLite 数据库文件路径")
		addr     = flag.String("listen", "127.0.0.1:8080", "监听地址（手机端只绑回环，不要用 0.0.0.0）")
		token    = flag.String("token", "", "Bearer token，留空则不校验（仅限本机调试）")
		initDB   = flag.Bool("init", false, "启动前建表（幂等）")
		media    = flag.String("media-root", "", "资源文件根目录（图片/视频本体），留空则媒体接口返回 404")
		thumbDir = flag.String("thumb-dir", "", "缩略图缓存目录，默认 <db 同目录>/thumbs；置 - 可关闭")
	)
	flag.Parse()

	if *thumbDir == "" {
		*thumbDir = filepath.Join(filepath.Dir(*dbPath), "thumbs")
	}
	if *thumbDir == "-" {
		*thumbDir = ""
	}
	if *media != "" {
		abs, err := filepath.Abs(*media)
		if err != nil {
			log.Fatalf("解析 media-root 失败: %v", err)
		}
		if st, err := os.Stat(abs); err != nil || !st.IsDir() {
			log.Fatalf("media-root 不是可读目录: %s", abs)
		}
		*media = abs
	}

	if dir := filepath.Dir(*dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Fatalf("创建数据目录失败: %v", err)
		}
	}

	db, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer db.Close()

	if *initDB {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if err := store.Init(ctx, db); err != nil {
			cancel()
			log.Fatalf("初始化 schema 失败: %v", err)
		}
		cancel()
		log.Printf("schema 已就绪: %s", *dbPath)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           httpapi.New(db, httpapi.Options{Token: *token, MediaRoot: *media, ThumbDir: *thumbDir}),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Printf("监听 http://%s（token %s）", *addr, masked(*token))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("服务启动失败: %v", err)
		}
	}()

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-sigCtx.Done()

	log.Printf("收到退出信号，正在关闭")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("关闭超时: %v", err)
	}
}

func masked(token string) string {
	if token == "" {
		return "未启用"
	}
	return "已启用"
}
