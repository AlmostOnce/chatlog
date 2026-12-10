package store

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed sql/schema.sql
var schemaSQL string

//go:embed sql/schema_fts.sql
var schemaFTSSQL string

// Open 打开 SQLite 并设置移动端需要的 pragma。
// maxOpenConns 固定为 1：SQLite 单写者模型，多连接只会引入 SQLITE_BUSY。
func Open(path string) (*sql.DB, error) {
	dsn := "file:" + path +
		"?_pragma=busy_timeout(5000)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_pragma=foreign_keys(1)"

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开数据库 %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("连接数据库 %s: %w", path, err)
	}
	return db, nil
}

// Init 建表，幂等。schema 语句按「空行分块 + 语句结束分号」切分后逐条执行。
func Init(ctx context.Context, db *sql.DB) error {
	for _, script := range []string{schemaSQL, schemaFTSSQL} {
		for _, stmt := range splitStatements(script) {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("执行 schema 失败: %w\n%s", err, stmt)
			}
		}
	}
	return nil
}

// splitStatements 按语句边界切分 DDL 脚本。
// 触发器体内的分号不能当作语句结束，只有以 END; 结尾时才算完。
func splitStatements(script string) []string {
	var out []string
	var chunk, code strings.Builder

	flush := func() {
		raw := strings.TrimSpace(chunk.String())
		hasCode := strings.TrimSpace(code.String()) != ""
		chunk.Reset()
		code.Reset()
		if hasCode {
			out = append(out, raw)
		}
	}

	for _, line := range strings.Split(script, "\n") {
		chunk.WriteString(line)
		chunk.WriteByte('\n')

		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "--") {
			code.WriteString(line)
			code.WriteByte('\n')
		}

		if !strings.HasSuffix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(trimmed), "END") ||
			!strings.Contains(strings.ToUpper(code.String()), "CREATE TRIGGER") {
			flush()
		}
	}
	flush()
	return out
}
