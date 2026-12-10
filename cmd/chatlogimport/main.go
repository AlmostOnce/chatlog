package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"time"

	"chatlog/internal/importer"
	"chatlog/internal/store"
)

func main() {
	var (
		input  = flag.String("input", "", "导出文件（*.json）或含 manifest.json 的导出目录")
		dbPath = flag.String("db", "./data/chatlog.db", "SQLite 数据库路径")
		initDB = flag.Bool("init", false, "导入前建表（幂等）")
		dryRun = flag.Bool("dry-run", false, "只解析与统计，不写库")
		sample = flag.Int("sample", 3, "dry-run 打印的样本条数")
	)
	flag.Parse()

	if strings.TrimSpace(*input) == "" {
		fmt.Fprintln(os.Stderr, "用法: chatlogimport -input <导出文件或目录> [-db <path>] [-init] [-dry-run]")
		flag.PrintDefaults()
		os.Exit(2)
	}

	db, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	if *initDB {
		if err := store.Init(ctx, db); err != nil {
			log.Fatalf("建表失败: %v", err)
		}
	}

	rep, err := importer.Run(ctx, importer.Options{
		DB:         db,
		Input:      *input,
		DryRun:     *dryRun,
		SampleSize: *sample,
	})
	if err != nil {
		log.Fatalf("导入失败: %v", err)
	}

	printReport(rep, *dryRun)
	if *dryRun {
		fmt.Println("\n以上为 dry-run 结果，未写入数据库。")
		return
	}

	vr, err := importer.Verify(ctx, db, rep.ConversationID)
	if err != nil {
		log.Fatalf("校验失败: %v", err)
	}
	issues := printVerify(rep, vr)
	if len(issues) > 0 {
		fmt.Printf("\n对拍未通过（%d 项），请先排查再继续。\n", len(issues))
		os.Exit(1)
	}
	fmt.Println("\n对拍通过。本命令可重复执行，不会产生重复数据。")
}

func printReport(rep *importer.Report, dryRun bool) {
	title := "导入完成"
	if dryRun {
		title = "解析结果（dry-run）"
	}
	fmt.Printf("%s\n", title)
	kv("来源", rep.Source)
	kv("会话 ID", rep.ConversationID)
	kv("会话", fmt.Sprintf("%s ↔ %s%s", rep.OwnerUIN, rep.PeerUIN, suffix(rep.DisplayName)))
	kv("读取条数", fmt.Sprintf("%d", rep.FileRows))
	if !dryRun {
		kv("入库条数", fmt.Sprintf("%d", rep.Inserted))
		kv("跳过重复", fmt.Sprintf("%d", rep.Duplicates))
	}
	kv("时间范围", fmt.Sprintf("%s ~ %s", dash(rep.FirstSentAt), dash(rep.LastSentAt)))
	kv("无文本消息", fmt.Sprintf("%d（图片/语音/系统提示等）", rep.EmptyTextCount))
	kv("本人发送", fmt.Sprintf("%d", rep.SelfCount))
	kv("系统消息", fmt.Sprintf("%d", rep.SystemCount))
	kv("已撤回", fmt.Sprintf("%d", rep.RecalledCount))
	kv("类型分布", formatTypes(rep.ByType))
	kv("耗时", rep.Elapsed.Round(time.Millisecond).String())

	for _, s := range rep.Samples {
		fmt.Printf("  · %s\n", s)
	}
}

// printVerify 打印对拍明细，返回未通过项。
func printVerify(rep *importer.Report, vr *importer.VerifyResult) []string {
	fmt.Printf("\n对拍校验\n")
	check("文件行数 == 表行数", rep.FileRows == vr.RowsInDB,
		fmt.Sprintf("%d / %d", rep.FileRows, vr.RowsInDB))
	check("SUM(message_count) == 表行数", vr.SumMessageCount == vr.RowsInDB,
		fmt.Sprintf("%d / %d", vr.SumMessageCount, vr.RowsInDB))
	check("sent_at 非空数 == 表行数", vr.NonNullSentAt == vr.RowsInDB,
		fmt.Sprintf("%d / %d", vr.NonNullSentAt, vr.RowsInDB))
	check("FTS 索引行数 == 全表行数", vr.FTSRows == vr.TotalRowsAll,
		fmt.Sprintf("%d / %d", vr.FTSRows, vr.TotalRowsAll))
	check("无重复 msg_id", vr.DuplicateMsgIDs == 0, fmt.Sprintf("重复 %d", vr.DuplicateMsgIDs))
	check("raw 兜底完整", vr.EmptyRaw == 0, fmt.Sprintf("空值 %d", vr.EmptyRaw))
	return vr.Problems(rep.FileRows)
}

func check(name string, ok bool, detail string) {
	mark := "通过"
	if !ok {
		mark = "未通过"
	}
	fmt.Printf("  [%s] %-28s %s\n", mark, name, detail)
}

func kv(label, value string) {
	fmt.Printf("  %s：%s\n", label, value)
}

func dash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func suffix(s string) string {
	if s == "" {
		return ""
	}
	return "（" + s + "）"
}

func formatTypes(m map[string]int64) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] == m[keys[j]] {
			return keys[i] < keys[j]
		}
		return m[keys[i]] > m[keys[j]]
	})
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, m[k]))
	}
	return strings.Join(parts, "  ")
}
