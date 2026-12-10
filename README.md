# chatlog

聊天记录本地检索服务（Go + SQLite + FTS5），设计依据见 [`docs/聊天记录数据库设计方案.md`](docs/聊天记录数据库设计方案.md) 附录 B/C。

## 目录

```
chatlog/
├── docs/聊天记录数据库设计方案.md  设计稿全文（含附录 A 选型 ADR / B 执行计划 / C DDL / D 容量）
├── go.mod                  module chatlog，go 1.24
├── sqlc.yaml               sqlc 配置：SQL 输入 → internal/dbgen
├── cmd/chatlogd/main.go    入口：flag、建表、HTTP、优雅退出
├── internal/
│   ├── store/
│   │   ├── sql/schema.sql      表与索引（sqlc 的 schema 输入）
│   │   ├── sql/schema_fts.sql  FTS5 虚拟表 + 同步触发器（仅运行时执行）
│   │   ├── sql/query.sql       5 条查询（sqlc 的 queries 输入）
│   │   ├── store.go            Open / Init / DDL 切分
│   │   └── search.go           检索双路径：>=3 字走 FTS5，1-2 字回退 LIKE
│   └── httpapi/server.go       路由 + Bearer 鉴权 + 5 个端点
└── 编译产物：dist/chatlogd-linux-arm64
```

## 首次运行（Windows）

```bash
go mod tidy                              # 拉取 modernc.org/sqlite，生成 go.sum
go run ./cmd/chatlogd -init -token dev   # 建表并启动，默认 ./data/chatlog.db
curl http://127.0.0.1:8080/healthz
curl -H "Authorization: Bearer dev" "http://127.0.0.1:8080/api/search?q=吃饭"
```

国内网络若拉不到依赖：

```bash
go env -w GOPROXY=https://goproxy.cn,direct
```

## 生成 sqlc 代码

```bash
go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest
sqlc generate     # 产物在 internal/dbgen/，不要手改
```

## 导入（QCE 导出）

支持两种导出形态，导入器自动识别：

| 输入 | 形态 | 会话身份来源 |
|---|---|---|
| 目录（含 `manifest.json`） | `manifest.json` + `chunks/*.jsonl` | `manifest.json` 的 `chatInfo` |
| 单个 `*.json` | `{metadata, chatInfo, statistics, messages, avatars}` | 顶层 `chatInfo` |

```bash
# 先看结构，不写库
go run ./cmd/chatlogimport -input "D:\导出目录" -init -dry-run

# 正式导入 + 对拍校验
go run ./cmd/chatlogimport -input "D:\导出目录" -db data/chatlog.db -init

# 单文件模式
go run ./cmd/chatlogimport -input "D:\export\xxx.json" -db data/chatlog.db
```

要点：

- **整批单事务**：中途失败整体回滚，重跑安全；已存在的 `msg_id` 走 `ON CONFLICT DO NOTHING` 跳过。
- **流式读取**：单文件模式按元素解码 `messages` 数组，分块模式用 `bufio.ReadBytes`（不用 `Scanner`，避免 64 KB 单行上限，合并转发会超）。
- **对拍六项**：文件行数 == 表行数 == `SUM(message_count)`、`sent_at` 非空、FTS 索引行数 == 全表行数、无重复 `msg_id`、`raw` 无空值。任一项不过则退出码 1。
- 测试数据在 `testdata/fixture/`（分块）与 `testdata/single/`（单文件），均为合成内容。

## 交叉编译到手机

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" \
  -o dist/chatlogd-linux-arm64 ./cmd/chatlogd
```

`modernc.org/sqlite` 是纯 Go 实现，`CGO_ENABLED=0` 即可交叉编译，不需要 NDK。

## 约定

- `sent_at` 统一存 UTC ISO8601（毫秒精度，`2024-05-01T12:00:00.000Z`），保证 TEXT 字典序 == 时间序。
- 游标用 `(sent_at, id)` 而不是 `(sent_at, msg_id)`：`msg_id` 位数不等，TEXT 排序不等于数值排序。
- `seq` 缺失时存 `NULL`，不能存空串，否则 `WHERE seq IS NOT NULL` 索引失效。
- `raw` 保存原始 JSONL 行，字段有遗漏时可回捞，不要省略。
