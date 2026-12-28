package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestInputBudget(t *testing.T) {
	dir := os.Getenv("WEKBGO_EMBEDDING_PACKAGE")
	if os.Getenv("WEKBGO_QUALITY_MODEL") != "1" || dir == "" {
		t.Skip("需要离线模型分词器")
	}
	t.Setenv("WEKBGO_EMBEDDING_TOKENIZER", filepath.Join(dir, "tokenizer.json"))
	t.Setenv("WEKBGO_EMBEDDING_TOKEN_LIMIT", "32")
	b, err := loadBudget()
	must(t, err)
	ctx := t.Context()
	text := "第一行 test\r\n\r\nhttps://example.org/" + strings.Repeat("段落/a/", 30) + "结束"
	original := chunk{Hit: Hit{Snippet: text, Start: 9, End: 9 + utf8.RuneCountInString(text), StartLine: 3}, prefix: "文件标题\n"}
	parts, err := b.split(ctx, []chunk{original})
	must(t, err)
	if len(parts) < 3 || parts[0].Snippet != "第一行 test\r\n\r\n" || parts[1].StartLine != 5 {
		t.Fatal(parts)
	}
	cursor := original.Start
	var joined string
	var inputs [][2]string
	for _, p := range parts {
		if p.Start != cursor || p.End <= cursor || p.input != p.prefix+p.Snippet {
			t.Fatal(p)
		}
		joined += p.Snippet
		cursor = p.End
		inputs = append(inputs, [2]string{"", p.input})
	}
	if joined != text || cursor != original.End {
		t.Fatal(joined)
	}
	ends, err := b.boundaries(ctx, inputs)
	must(t, err)
	for _, part := range ends {
		if len(part) != 1 {
			t.Fatal("窗口超限", part)
		}
	}
	b.queryPrefix = strings.Repeat("压", 30)
	if _, err := (model{budget: b}).embedQuery(ctx, []string{"查询"}); err == nil || !strings.Contains(err.Error(), "前缀") {
		t.Fatal(err)
	}
}
