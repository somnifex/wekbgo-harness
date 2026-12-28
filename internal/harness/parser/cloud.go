package parser

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"time"
)

// 云端分片可能省略空白页。只接受在原件中可核实的空白，禁止把缺页正文归到相邻页。
func matchCloudPages(ctx context.Context, data []byte, pages []Page, declared string) ([]Page, error) {
	native, err := readLocal(ctx, "pdf", data)
	if err != nil {
		return nil, err
	}
	if declared != "" && declared != strconv.Itoa(len(native)) {
		return nil, ErrFormat
	}
	return alignPages(native, pages)
}

func alignPages(native, pages []Page) ([]Page, error) {
	aligned := make([]Page, len(native))
	for _, p := range pages {
		if p.Number < 1 || p.Number > len(native) || aligned[p.Number-1].Number != 0 {
			return nil, ErrFormat
		}
		aligned[p.Number-1] = p
	}
	for i, source := range native {
		page := &aligned[i]
		if source.Number != i+1 {
			return nil, ErrFormat
		}
		if page.Number == 0 {
			if !source.Blank {
				return nil, ErrFormat
			}
			*page = source
			continue
		}
		page.Geometry = source.Geometry
		if page.Review || source.Review || len(source.Tables) == 0 || len(source.Layouts) != len(source.Tables) {
			continue
		}
		tables := page.Tables
		if len(tables) == 0 {
			tables = transcriptionTables(page.Text)
		}
		if !slices.EqualFunc(source.Tables, tables, func(a, b [][]string) bool { return slices.EqualFunc(a, b, slices.Equal[[]string]) }) {
			continue
		}
		page.Tables = tables
		page.Layouts = source.Layouts
	}
	return aligned, nil
}

//go:embed cloud.py
var cloudScript string

func cloudParts(ctx context.Context, data []byte) (int, map[int][]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	py := os.Getenv("WEKBGO_PYTHON")
	if py == "" {
		py = "python"
	}
	cmd := exec.CommandContext(ctx, py, "-I", "-B", "-c", cloudScript)
	buf := limitedOutput{limit: MaxFileSize + 12*maxPages + 4}
	cmd.Env = localEnv()
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = &buf
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		return 0, nil, errors.New("PDF 分片失败，请检查文档组件、页数及单页大小")
	}
	return decodeParts(buf.Bytes())
}

func decodeParts(data []byte) (int, map[int][]byte, error) {
	if len(data) < 4 {
		return 0, nil, ErrFormat
	}
	count := int(binary.BigEndian.Uint32(data))
	if count < 1 || count > maxPages {
		return 0, nil, ErrLimit
	}
	chunks := map[int][]byte{}
	data = data[4:]
	for next := 1; next <= count; {
		if len(data) < 12 {
			return 0, nil, ErrFormat
		}
		first, last, n := int(binary.BigEndian.Uint32(data)), int(binary.BigEndian.Uint32(data[4:])), int(binary.BigEndian.Uint32(data[8:]))
		data = data[12:]
		if first != next || last < first || last > count || last-first >= 100 || n < 5 || n > 10<<20 || n > len(data) || !bytes.HasPrefix(data[:n], []byte("%PDF-")) {
			return 0, nil, ErrFormat
		}
		chunks[first] = data[:n:n]
		next = last + 1
		data = data[n:]
	}
	if len(data) != 0 {
		return 0, nil, ErrFormat
	}
	return count, chunks, nil
}
