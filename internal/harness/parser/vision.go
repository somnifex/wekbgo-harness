package parser

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"maps"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var numericToken = regexp.MustCompile(`[+−-]?[0-9]+(?:[.,][0-9]+)*%?`)

var axisUnit = regexp.MustCompile(`[（(][^()（）]{1,15}[)）]$`)

// 只选择有两处单位、同一水平线刻度且没有长段正文的候选图。
func ChartCandidate(p Page) bool {
	if len(p.Tables) > 0 || len(p.Regions) > 48 {
		return false
	}
	top, bottom, scale := false, false, false
	var ticks []Region
	for _, r := range p.Regions {
		b := r.Box
		if len(b) != 4 || r.Confidence <= 0 || len([]rune(r.Text)) > 48 {
			return false
		}
		label := strings.TrimSpace(r.Text)
		if axisUnit.MatchString(label) {
			top = top || b[3] < 0.4
			bottom = bottom || b[1] > 0.6
		}
		if label == "" || b[1] < 0.55 || numericToken.FindString(label) != label {
			continue
		}
		for _, prior := range ticks {
			if math.Abs(prior.Box[1]-b[1]) < 0.03 && math.Abs(prior.Box[0]-b[0]) > 0.1 {
				scale = true
			}
		}
		ticks = append(ticks, r)
	}
	return top && bottom && scale
}

// 原生文字层中可核对的数值必须保留，包括负号、单位百分号及出现次数。
func ConflictingNumbers(original Page, transcription string) bool {
	if ChartCandidate(original) {
		// 校验标签中的数字。坐标轴刻度不能作为数据点的依据。
		labels := map[string]int{}
		for _, r := range original.Regions {
			label := strings.TrimSpace(r.Text)
			if numericToken.FindString(label) == label {
				continue
			}
			for _, n := range numericToken.FindAllString(label, -1) {
				labels[n]++
			}
		}
		for _, n := range numericToken.FindAllString(transcription, -1) {
			labels[n]--
			if labels[n] < 0 {
				return true
			}
		}
		return false
	}
	if original.Review || (len(original.Regions) == 0 && len(original.Tables) == 0) {
		return false
	}
	for _, line := range original.Regions {
		if line.Confidence > 0 {
			return false
		}
	}
	values := func(s string) map[string]int {
		n := map[string]int{}
		s = imageReference.ReplaceAllString(s, "")
		s = strings.NewReplacer("−", "-", "％", "%", "\\%", "%").Replace(s)
		for _, value := range numericToken.FindAllString(s, -1) {
			n[value]++
		}
		return n
	}
	if len(original.Tables) > 0 {
		tables := transcriptionTables(transcription)
		if len(tables) != len(original.Tables) {
			return true
		}
		for i, table := range original.Tables {
			if len(table) != len(tables[i]) {
				return true
			}
			for r, row := range table {
				if len(row) != len(tables[i][r]) {
					return true
				}
				for c, cell := range row {
					if !maps.Equal(values(cell), values(tables[i][r][c])) {
						return true
					}
				}
			}
		}
	}
	return !maps.Equal(values(original.Text), values(transcription))
}

// 只比较有明确行列边界的表格。无法定位单元格的转录交给用户复核。
func transcriptionTables(text string) [][][]string {
	if renderedTable.MatchString(text) {
		page := Page{Text: text}
		extractTables(&page)
		if page.Review {
			return nil
		}
		return page.Tables
	}
	var tables [][][]string
	var rows [][]string
	for line := range strings.SplitSeq(text+"\n", "\n") {
		line = strings.TrimSpace(line)
		if len(line) < 2 || line[0] != '|' || line[len(line)-1] != '|' {
			if len(rows) > 0 {
				tables = append(tables, rows)
				rows = nil
			}
			continue
		}
		if len(rows) == 1 && strings.Contains(line, "---") && strings.Trim(line, " -:|") == "" {
			continue
		}
		if strings.Contains(line, "\\|") {
			return nil
		}
		cells := strings.Split(line[1:len(line)-1], "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		rows = append(rows, cells)
	}
	return tables
}

// Keep a narrow context margin, but attribute each pixel to exactly one tile.
func visionPage(ctx context.Context, data []byte, n int, o Options, reserve func(int) error) (Page, error) {
	return processImage(ctx, data, Page{Number: n}, 0, func(png []byte, id string) (Page, error) {
		if err := reserve(n); err != nil {
			return Page{}, err
		}
		if id == "" {
			return vision(ctx, png, n, o)
		}
		return vision(ctx, png, n, o, id)
	})
}

type Tile struct {
	Region string `json:"region"`
	Image  []byte `json:"image,omitempty"`
	Text   string `json:"text,omitempty"`
	Review bool   `json:"review,omitempty"`
}

func PreviewTiles(ctx context.Context, data []byte, source Page, edge int) ([]Tile, error) {
	var tiles []Tile
	total := 0
	_, err := processImage(ctx, data, source, edge, func(png []byte, id string) (Page, error) {
		total += len(png)
		if total > 16<<20 {
			return Page{}, ErrLimit
		}
		tiles = append(tiles, Tile{Region: id, Image: png})
		return Page{}, nil
	})
	return tiles, err
}
func MergeTiles(ctx context.Context, data []byte, source Page, edge int, tiles []Tile) (Page, error) {
	if len(tiles) > 128 {
		return Page{}, ErrLimit
	}
	byID := make(map[string]Tile, len(tiles))
	for _, tile := range tiles {
		if _, duplicate := byID[tile.Region]; duplicate || strings.TrimSpace(tile.Text) == "" || len(tile.Image) > 0 {
			return Page{}, ErrFormat
		}
		byID[tile.Region] = tile
	}
	page, err := processImage(ctx, data, source, edge, func(_ []byte, id string) (Page, error) {
		t, ok := byID[id]
		if !ok {
			return Page{}, ErrFormat
		}
		delete(byID, id)
		return Page{Number: source.Number, Text: t.Text, Review: t.Review}, nil
	})
	if err == nil && len(byID) != 0 {
		return Page{}, ErrFormat
	}
	return page, err
}

// 在原页坐标系内重算切分，预览和回收结果使用同一份版面信息。
func processImage(ctx context.Context, data []byte, source Page, requested int, read func([]byte, string) (Page, error)) (Page, error) {
	edge, _ := strconv.Atoi(os.Getenv("WEKBGO_VLM_MAX_EDGE"))
	if edge < 256 || edge > 4096 {
		edge = 2200
	}
	if requested != 0 {
		if requested < 256 || requested > 4096 {
			return Page{}, ErrLimit
		}
		edge = min(edge, requested)
	}
	cfg, e := png.DecodeConfig(bytes.NewReader(data))
	if e != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 40000000/cfg.Height {
		return Page{}, ErrFormat
	}
	if max(cfg.Width, cfg.Height) <= edge {
		return read(data, "")
	}
	src, e := png.Decode(bytes.NewReader(data))
	if e != nil {
		return Page{}, ErrFormat
	}
	page := Page{Number: source.Number}
	pad := edge / 32
	xb, yb := gridBoundaries(source, cfg.Width, cfg.Height)
	headTop, headBottom := 0, 2*pad
	if len(yb) > 0 {
		start := int(math.Floor(source.Layouts[0].Cells[0][0][1] * float64(cfg.Height)))
		if yb[0] > start && yb[0]-start <= edge/3 {
			headTop, headBottom = start, yb[0]
		}
	}
	xs := cuts(cfg.Width, edge, pad, 0, xb)
	ys := cuts(cfg.Height, edge, pad, headBottom-headTop, yb)
	cols, rows := len(xs)-1, len(ys)-1
	if cols <= 0 || rows <= 0 || cols*rows > 128 {
		return Page{}, ErrLimit
	}
	var parts []string
	for y := 0; y < rows; y++ {
		var line []string
		for x := 0; x < cols; x++ {
			if ctx.Err() != nil {
				return Page{}, ctx.Err()
			}
			core := image.Rect(xs[x], ys[y], xs[x+1], ys[y+1])
			crop := image.Rect(core.Min.X-overlap(core.Min.X, pad, xb), core.Min.Y-overlap(core.Min.Y, pad, yb),
				core.Max.X+overlap(core.Max.X, pad, xb), core.Max.Y+overlap(core.Max.Y, pad, yb)).Intersect(src.Bounds())
			header := 0
			if y > 0 {
				header = headBottom - headTop
			}
			tile := image.NewRGBA(image.Rect(0, 0, crop.Dx(), crop.Dy()+header))
			draw.Draw(tile, image.Rect(0, 0, crop.Dx(), header), src, image.Pt(crop.Min.X, headTop), draw.Src)
			draw.Draw(tile, image.Rect(0, header, crop.Dx(), tile.Bounds().Dy()), src, crop.Min, draw.Src)
			var buf bytes.Buffer
			if e = png.Encode(&buf, tile); e != nil {
				return Page{}, e
			}
			id := fmt.Sprintf("%d-%d:%v", x, y, core.Sub(crop.Min).Add(image.Pt(0, header)))
			result, err := read(buf.Bytes(), id)
			if err != nil {
				return Page{}, err
			}
			page.Review = page.Review || result.Review
			w, h := float64(cfg.Width), float64(cfg.Height)
			box := []float64{float64(core.Min.X) / w, float64(core.Min.Y) / h, float64(core.Max.X) / w, float64(core.Max.Y) / h}
			page.Regions = append(page.Regions, Region{Box: box, Text: result.Text})
			line = append(line, strings.TrimSpace(strings.ReplaceAll(result.Text, "\r\n", "\n")))
		}
		text, ok := joinTileColumns(line)
		page.Review = page.Review || !ok
		if y > 0 {
			h1, h2 := tableHeading(parts[0]), tableHeading(text)
			if h1 != "" && h2 != "" && sameHeader(h1, h2) {
				text = strings.TrimPrefix(text, h2)
			} else if h1 != "" || h2 != "" {
				page.Review = true
			}
		}
		parts = append(parts, text)
	}
	page.Text = strings.Join(parts, "\n")
	return page, nil
}

// 单张规则表优先沿单元格边界分区，续行附上第一行表头。
// 缺少边界时使用重叠网格。行列有歧义的结果在合并时交给用户复核。
func gridBoundaries(p Page, width, height int) (xs, ys []int) {
	if len(p.Layouts) != 1 || len(p.Layouts[0].Cells) < 2 {
		return nil, nil
	}
	cells := p.Layouts[0].Cells
	for i, row := range cells {
		if len(row) == 0 || len(row) != len(cells[0]) {
			return nil, nil
		}
		for j, b := range row {
			if len(b) != 4 || !(0 <= b[0] && b[0] < b[2] && b[2] <= 1 && 0 <= b[1] && b[1] < b[3] && b[3] <= 1) {
				return nil, nil
			}
			if b[1] != row[0][1] || b[3] != row[0][3] || b[0] != cells[0][j][0] || b[2] != cells[0][j][2] {
				return nil, nil
			}
			if j > 0 && b[0] != row[j-1][2] || i > 0 && b[1] != cells[i-1][0][3] {
				return nil, nil
			}
			if i == 0 && j > 0 {
				xs = append(xs, int(math.Round(b[0]*float64(width))))
			}
		}
		if i > 0 {
			ys = append(ys, int(math.Round(row[0][1]*float64(height))))
		}
	}
	return xs, ys
}

func cuts(size, edge, pad, header int, boundaries []int) []int {
	if size <= edge {
		return []int{0, size}
	}
	out := []int{0}
	for start := 0; ; {
		if len(out) > 128 {
			return nil
		}
		span := edge - 2*pad
		if start > 0 {
			span -= header
		}
		if size-start <= span {
			return append(out, size)
		}
		end := start + span
		i, _ := slices.BinarySearch(boundaries, end+1)
		if i > 0 && boundaries[i-1] > start {
			end = boundaries[i-1]
		} else {
			count := (size - start + span - 1) / span
			end = start + (size-start)/count
		}
		out = append(out, end)
		start = end
	}
}

// 切在网格线上时只保留边框，避免把相邻单元格的半个字当作新列。
func overlap(at, pad int, boundaries []int) int {
	if _, ok := slices.BinarySearch(boundaries, at); ok {
		return 2
	}
	return pad
}

func sameHeader(a, b string) bool {
	parts := func(s string) []string {
		line, _, _ := strings.Cut(s, "\n")
		cells := strings.Split(line, "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		return cells
	}
	return slices.Equal(parts(a), parts(b))
}

func tableHeading(s string) string {
	lines := strings.SplitN(s, "\n", 3)
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "|") || !strings.Contains(lines[1], "---") || strings.Trim(lines[1], " -:|") != "" {
		return ""
	}
	return lines[0] + "\n" + lines[1] + "\n"
}

// Different row counts cannot be reconciled without guessing the missing cells.
func joinTileColumns(cols []string) (string, bool) {
	if len(cols) == 1 && tableHeading(cols[0]) == "" {
		return cols[0], true
	}
	var rows []string
	for _, s := range cols {
		lines := strings.Split(strings.TrimSpace(s), "\n")
		if tableHeading(s) == "" || rows != nil && len(rows) != len(lines) {
			return strings.Join(cols, "\n"), false
		}
		if rows == nil {
			rows = make([]string, len(lines))
		}
		columns := strings.Count(lines[0], "|")
		for i, v := range lines {
			v = strings.TrimSpace(v)
			if columns < 2 || !strings.HasPrefix(v, "|") || !strings.HasSuffix(v, "|") || strings.Count(v, "|") != columns || strings.Contains(v, "\\|") {
				return strings.Join(cols, "\n"), false
			}
			rows[i] = strings.TrimSuffix(rows[i], "|") + v
		}
	}
	return strings.Join(rows, "\n"), true
}
