package importer

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// errStopWalk 用于在流式解析中提前结束（读完 chatInfo 就不再往后扫）。
var errStopWalk = errors.New("walk stopped")

// export 是一份导出数据的统一视图，屏蔽单文件 JSON 与分块 JSONL 的差异。
type export struct {
	Root     string
	ChatInfo map[string]any
	Stats    map[string]any
	Source   string
	stream   func(onMsg func(json.RawMessage) error) error
}

func openExport(input string) (*export, error) {
	info, err := os.Stat(input)
	if err != nil {
		return nil, fmt.Errorf("无法访问 %q: %w", input, err)
	}
	if info.IsDir() {
		return openDirExport(input)
	}
	if strings.EqualFold(filepath.Base(input), "manifest.json") {
		return openDirExport(filepath.Dir(input))
	}
	return openFileExport(input)
}

// openDirExport 处理分块模式：manifest.json 提供会话身份，chunks/*.jsonl 提供消息。
func openDirExport(dir string) (*export, error) {
	hdr, err := readHeader(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}

	chunks, _ := filepath.Glob(filepath.Join(dir, "chunks", "*.jsonl"))
	if len(chunks) == 0 {
		chunks, _ = filepath.Glob(filepath.Join(dir, "*.jsonl"))
	}
	if len(chunks) == 0 {
		return nil, fmt.Errorf("%s 下未找到 chunks/*.jsonl", dir)
	}
	sort.Strings(chunks) // c000001.jsonl 的数字序与字典序一致

	return &export{
		Root:     dir,
		ChatInfo: hdr.chatInfo,
		Stats:    hdr.statistics,
		Source:   dir,
		stream: func(onMsg func(json.RawMessage) error) error {
			for _, p := range chunks {
				if err := streamJSONL(p, onMsg); err != nil {
					return fmt.Errorf("%s: %w", filepath.Base(p), err)
				}
			}
			return nil
		},
	}, nil
}

// openFileExport 处理单文件模式：顶层对象的 messages 数组按元素流式解码，
// 不把整个数组读进内存（80 万条的 json 可能超过 1 GB）。
func openFileExport(path string) (*export, error) {
	hdr, err := readHeader(path)
	if err != nil {
		return nil, err
	}
	return &export{
		Root:     filepath.Dir(path),
		ChatInfo: hdr.chatInfo,
		Stats:    hdr.statistics,
		Source:   path,
		stream: func(onMsg func(json.RawMessage) error) error {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			return walkObject(f, func(key string, dec *json.Decoder) error {
				if key != "messages" {
					var skip json.RawMessage
					return dec.Decode(&skip)
				}
				return walkArray(dec, onMsg)
			})
		},
	}, nil
}

type header struct {
	chatInfo   map[string]any
	statistics map[string]any
	metadata   map[string]any
}

// readHeader 只读到 messages 键为止，因此对大文件也几乎是瞬时完成。
func readHeader(path string) (*header, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开 %s: %w", path, err)
	}
	defer f.Close()

	h := &header{}
	err = walkObject(f, func(key string, dec *json.Decoder) error {
		switch key {
		case "messages":
			return errStopWalk
		case "chatInfo":
			return dec.Decode(&h.chatInfo)
		case "statistics":
			return dec.Decode(&h.statistics)
		case "metadata":
			return dec.Decode(&h.metadata)
		default:
			var skip json.RawMessage
			return dec.Decode(&skip)
		}
	})
	if err != nil && !errors.Is(err, errStopWalk) {
		return nil, fmt.Errorf("解析 %s 头部: %w", filepath.Base(path), err)
	}
	if len(h.chatInfo) == 0 {
		return nil, fmt.Errorf("%s 中缺少 chatInfo，无法确定会话身份；请保持导出目录完整", filepath.Base(path))
	}
	return h, nil
}

// walkObject 逐键遍历顶层 JSON 对象，把每个值的解码交给回调。
func walkObject(r io.Reader, onKey func(key string, dec *json.Decoder) error) error {
	dec := json.NewDecoder(r)
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return fmt.Errorf("顶层不是 JSON 对象")
	}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := kt.(string)
		if err := onKey(key, dec); err != nil {
			return err
		}
	}
	_, err = dec.Token() // 收尾 '}'
	return err
}

func walkArray(dec *json.Decoder, onMsg func(json.RawMessage) error) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return fmt.Errorf("messages 不是数组")
	}
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		if err := onMsg(raw); err != nil {
			return err
		}
	}
	_, err = dec.Token() // 收尾 ']'
	return err
}

// streamJSONL 用 ReadBytes 而不是 Scanner：合并转发单行可能超过 Scanner 的 64 KB 上限。
func streamJSONL(path string, onMsg func(json.RawMessage) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	br := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			if e := onMsg(json.RawMessage(trimmed)); e != nil {
				return e
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
