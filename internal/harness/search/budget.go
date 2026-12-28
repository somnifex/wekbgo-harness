package search

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed budget.py
var budgetScript string

type tokenBudget struct{ file, digest, limit, queryPrefix string }

func loadBudget() (tokenBudget, error) {
	var b tokenBudget
	b.file = os.Getenv("WEKBGO_EMBEDDING_TOKENIZER")
	if b.file == "" {
		return b, nil
	}
	b.limit = os.Getenv("WEKBGO_EMBEDDING_TOKEN_LIMIT")
	b.queryPrefix = os.Getenv("WEKBGO_EMBEDDING_QUERY_PREFIX")
	n, err := strconv.Atoi(b.limit)
	if err != nil || n < 8 || n > 1048576 || !filepath.IsAbs(b.file) {
		return b, errors.New("请检查分词器路径与输入词元上限")
	}
	f, err := os.Open(b.file)
	if err != nil {
		return b, errors.New("无法读取嵌入模型分词器")
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, io.LimitReader(f, 64<<20+1))
	if err != nil || size == 0 || size > 64<<20 {
		return b, errors.New("分词器文件大小无效")
	}
	b.digest = fmt.Sprintf("%x", h.Sum(nil))
	return b, nil
}

func (b tokenBudget) boundaries(ctx context.Context, pairs [][2]string) ([][]int, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := pythonCommand(ctx, budgetScript, b.file, b.digest, b.limit)
	body, err := json.Marshal(pairs)
	if err != nil {
		return nil, err
	}
	cmd.Stdin = bytes.NewReader(body)
	raw, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 3 {
		return nil, errors.New("标题或前缀占满输入预算，请调整词元上限")
	}
	var ends [][]int
	if err != nil || json.Unmarshal(raw, &ends) != nil || len(ends) != len(pairs) {
		return nil, errors.New("无法核对词元上限，请检查分词器和本地向量组件")
	}
	return ends, nil
}

func (b tokenBudget) split(ctx context.Context, chunks []chunk) ([]chunk, error) {
	pairs := make([][2]string, len(chunks))
	for i, c := range chunks {
		pairs[i] = [2]string{c.prefix, c.Snippet}
	}
	ends, err := b.boundaries(ctx, pairs)
	if err != nil {
		return nil, err
	}
	var out []chunk
	for i, c := range chunks {
		runes := []rune(c.Snippet)
		start, line := 0, c.StartLine
		for _, end := range ends[i] {
			if end <= start || end > len(runes) {
				return nil, errors.New("分词区间无效")
			}
			part := c
			part.Snippet = string(runes[start:end])
			part.input = c.prefix + part.Snippet
			part.Start, part.End = c.Start+start, c.Start+end
			if line > 0 {
				part.StartLine = line
				part.EndLine = line + strings.Count(strings.TrimSuffix(part.Snippet, "\n"), "\n")
				line += strings.Count(part.Snippet, "\n")
			}
			if strings.TrimSpace(part.Snippet) != "" {
				out = append(out, part)
			}
			start = end
		}
		if start != len(runes) {
			return nil, errors.New("分词结果不完整")
		}
	}
	return out, nil
}

func (m model) embedQuery(ctx context.Context, inputs []string) ([][]float32, error) {
	if m.budget.file == "" {
		return m.embed(ctx, inputs)
	}
	pairs := make([][2]string, len(inputs))
	for i, text := range inputs {
		pairs[i] = [2]string{m.budget.queryPrefix, text}
	}
	ends, err := m.budget.boundaries(ctx, pairs)
	if err != nil {
		return nil, err
	}
	queries := make([]string, len(inputs))
	for i, parts := range ends {
		if len(parts) != 1 {
			return nil, errors.New("查询超出向量模型输入上限，请缩短问题")
		}
		queries[i] = m.budget.queryPrefix + inputs[i]
	}
	return m.embed(ctx, queries)
}
