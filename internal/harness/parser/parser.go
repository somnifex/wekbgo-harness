// Package parser turns caller-authorized document bytes into searchable pages.
package parser

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"strings"
	"unicode/utf8"
)

const MaxFileSize = 128 << 20
const maxResult = 32 << 20
const maxPages = 2000

var ErrReview = errors.New("无可检索正文，请复核扫描页或启用图像识别")

var ErrLimit = errors.New("文档超出解析限制")
var ErrFormat = errors.New("文档格式不支持或内容损坏")

type Options struct {
	NativeOnly, Transcript       bool
	Mode, MinerUMode, LayoutMode string
	Endpoint, Model, Key         string
	InsecureTLS                  bool
	AllowRemote, AllPages        bool
	Authorize                    func(hash, service string, page int) bool
}

type SheetCell struct {
	Raw     string `json:"raw"`
	Format  string `json:"format"`
	Formula string `json:"formula,omitempty"`
	Cached  string `json:"cached,omitempty"`
}
type Geometry struct {
	Frame       int       `json:"frame"`
	Orientation int       `json:"orientation,omitempty"`
	Rotation    int       `json:"rotation"`
	Crop        []float64 `json:"crop,omitempty"`
	Scale       float64   `json:"scale,omitempty"`
	Size        []float64 `json:"size,omitempty"`
	Pixels      []int     `json:"pixels,omitempty"`
	Deskew      float64   `json:"deskew,omitempty"`
	InverseGrid []float64 `json:"inverseGrid,omitempty"`
}

type SuspectCell struct {
	Row    int        `json:"row"`
	Column int        `json:"column"`
	Reason string     `json:"reason"`
	Box    [4]float64 `json:"box"`
}

type Page struct {
	FigureIssue        string                 `json:"figureIssue,omitempty"`
	FigureScan         bool                   `json:"figureScan,omitempty"`
	Detect             bool                   `json:"detect,omitempty"`
	Figures            []Figure               `json:"figures,omitempty"`
	Source             string                 `json:"source,omitempty"`
	Issue              string                 `json:"issue,omitempty"`
	Suspects           []SuspectCell          `json:"suspects,omitempty"`
	Geometry           *Geometry              `json:"geometry,omitempty"`
	TableSpans         []TableSpan            `json:"tableSpans,omitempty"`
	MergedRanges       [][4]int               `json:"mergedRanges,omitempty"`
	ReviewCells        [][2]int               `json:"reviewCells,omitempty"`
	ReviewBlocks       []int                  `json:"reviewBlocks,omitempty"`
	Blocks             [][2]int               `json:"blocks,omitempty"`
	Cells              map[string]SheetCell   `json:"cells,omitempty"`
	HeaderRows         int                    `json:"headerRows,omitempty"`
	Headers            []string               `json:"headers,omitempty"`
	Inherited          map[int]map[int]string `json:"inherited,omitempty"`
	Attachments        []string               `json:"attachments,omitempty"`
	Topics             [][]string             `json:"topics,omitempty"`
	RowLines           [][2]int               `json:"rowLines,omitempty"`
	Number             int                    `json:"number"`
	Text               string                 `json:"text"`
	Sheet              string                 `json:"sheet,omitempty"`
	Review             bool                   `json:"review,omitempty"`
	Complex            bool                   `json:"complex,omitempty"`
	Blank              bool                   `json:"blank,omitempty"`
	Start              int                    `json:"start"`
	End                int                    `json:"end"`
	Tables             [][][]string           `json:"tables,omitempty"`
	Merged             []string               `json:"merged,omitempty"`
	Regions            []Region               `json:"regions,omitempty"`
	Images             []TableImage           `json:"images,omitempty"`
	Layouts            []TableLayout          `json:"tableLayouts,omitempty"`
	ContinuationReview string                 `json:"continuationReview,omitempty"`
	Continuation       *Continuation          `json:"continuation,omitempty"`
}

type Region struct {
	Characters [][4]uint16 `json:"characters,omitempty"`
	Margin     bool        `json:"margin,omitempty"`
	Level      int         `json:"level,omitempty"`
	Box        []float64   `json:"box"`
	Text       string      `json:"text"`
	Confidence float64     `json:"confidence,omitempty"`
}

type Artifact struct {
	OmitImages bool   `json:"omitImages,omitempty"`
	OmitTables bool   `json:"omitTables,omitempty"`
	Version    int    `json:"version"`
	Hash       string `json:"hash"`
	Engine     string `json:"engine"`
	Text       string `json:"text"`
	Pages      []Page `json:"pages"`
	Review     []int  `json:"review,omitempty"`
}

func FromEnv() Options {
	mode := os.Getenv("WEKBGO_PARSER")
	prefix := "WEKBGO_MINERU_"
	if mode == "vlm" {
		prefix = "WEKBGO_VLM_"
	}
	return Options{Mode: mode, LayoutMode: os.Getenv("WEKBGO_MINERU_LAYOUT"), MinerUMode: os.Getenv("WEKBGO_MINERU_MODE"), Endpoint: os.Getenv(prefix + "URL"), Model: os.Getenv(prefix + "MODEL"), Key: os.Getenv(prefix + "KEY"), InsecureTLS: os.Getenv("WEKBGO_MINERU_INSECURE_TLS") == "true", AllPages: os.Getenv("WEKBGO_PARSE_ALL") == "true", AllowRemote: os.Getenv("WEKBGO_ALLOW_REMOTE_PARSE") == "true"}
}

func ext(name string) string { return strings.ToLower(strings.TrimPrefix(filepath.Ext(name), ".")) }
func Supported(name string) bool {
	switch ext(name) {
	case "txt", "md", "markdown", "json", "csv", "tsv", "html", "htm", "mhtml", "mht", "wps", "et", "ods", "dps", "pdf", "docx", "xlsx", "pptx", "doc", "xls", "ppt", "epub", "xmind", "png", "jpg", "jpeg", "bmp", "tif", "tiff", "webp", "gif":
		return true
	}
	return false
}
func Validate(name string, b []byte) error { return preflight(name, b) }
func preflight(name string, b []byte) error {
	if len(b) > MaxFileSize {
		return ErrLimit
	}
	if !Supported(name) || len(b) == 0 {
		return ErrFormat
	}
	switch ext(name) {
	case "pdf":
		if !bytes.Contains(b[:min(1024, len(b))], []byte("%PDF-")) {
			return ErrFormat
		}
	case "doc", "xls", "ppt", "wps", "et", "dps":
		// 转换器有时将截断的 OLE 文件当作纯文本打开。保留其他兼容格式的探测路径。
		if bytes.HasPrefix(b, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}) {
			if len(b) < 512 || binary.LittleEndian.Uint16(b[28:]) != 0xfffe {
				return ErrFormat
			}
			shift := binary.LittleEndian.Uint16(b[30:])
			if shift != 9 && shift != 12 {
				return ErrFormat
			}
			sector := 1 << shift
			if len(b)%sector != 0 || len(b)/sector < 3 || int64(binary.LittleEndian.Uint32(b[48:])) >= int64(len(b)/sector-1) {
				return ErrFormat
			}
		}
	case "xlsx", "pptx", "docx", "xmind", "epub", "ods":
		z, e := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if e != nil {
			return ErrFormat
		}
		if len(z.File) > 10000 {
			return ErrLimit
		}
		var total uint64
		for _, f := range z.File {
			if f.Flags&1 != 0 || f.UncompressedSize64 > 64<<20 {
				return ErrLimit
			}
			total += f.UncompressedSize64
			if total > 256<<20 {
				return ErrLimit
			}
		}
	}
	return nil
}

func Parse(ctx context.Context, name string, data []byte, options ...Options) (Artifact, error) {
	if err := ctx.Err(); err != nil {
		return Artifact{}, err
	}
	if err := preflight(name, data); err != nil {
		return Artifact{}, err
	}
	o := FromEnv()
	if len(options) > 0 {
		o = options[0]
	}
	if o.Mode == "" {
		o.Mode = "auto"
	}
	if o.LayoutMode == "" && o.Mode == "mineru" {
		o.LayoutMode = os.Getenv("WEKBGO_MINERU_LAYOUT")
	}
	if o.MinerUMode == "" {
		o.MinerUMode = "compatible"
	}
	a := Artifact{Version: 1, Hash: fmt.Sprintf("%x", sha256.Sum256(data)), Engine: "local"}
	switch o.Mode {
	case "auto", "local", "vlm", "mineru":
	default:
		return a, errors.New("未知解析方式")
	}
	format := ext(name)
	if o.Mode == "mineru" && o.MinerUMode != "compatible" && isVisual(format) {
		if o.MinerUMode == "local" {
			if err := localMiner(ctx, format, data, &a); err != nil {
				return a, err
			}
			return a.Finalize(ctx)
		}
		if format == "pdf" {
			return a, errors.New("此接口要求 PDF 原件，请改用智能解析或 MinerU 图片兼容接口")
		}
		if !o.AllPages || !o.allowed(a.Hash, 0) {
			return a, errors.New("完整文档解析需要明确授权原件上传")
		}
		pages, err := miner(ctx, format, data, o)
		if err != nil {
			return a, err
		}
		a.Pages = pages
		a.Engine = "mineru/" + o.MinerUMode
	} else {
		if o.Transcript && format == "pdf" {
			format = "text-pdf"
		} else if o.NativeOnly && isVisual(format) {
			format = "native-" + format
		}
		pages, err := local(ctx, format, data)
		if err != nil {
			return a, err
		}
		a.Pages = pages
		if isVisual(format) && (o.Mode == "mineru" || o.Mode == "vlm") {
			if err := enhance(ctx, &a, name, data, o); err != nil {
				return a, err
			}
		}
	}
	return a.Finalize(ctx)
}
func isVisual(format string) bool {
	switch format {
	case "pdf", "png", "jpg", "jpeg", "bmp", "tif", "tiff", "webp", "gif":
		return true
	}
	return false
}
func (o Options) allowed(hash string, n int) bool {
	if !o.AllowRemote || o.Authorize == nil {
		return o.AllowRemote
	}
	if !o.Authorize(hash, o.Endpoint, n) {
		return false
	}
	return o.Mode != "mineru" || o.LayoutMode != "service" || o.Authorize(hash, os.Getenv("WEKBGO_LAYOUT_URL"), n)
}

// Finalize recomputes the searchable text after host-assisted page review.
func (a Artifact) Finalize(ctx context.Context) (Artifact, error) {
	a.Review = nil
	a.Text = ""
	if len(a.Pages) > maxPages {
		return Artifact{}, ErrLimit
	}
	var buf strings.Builder
	offset := 0
	prev := 0
	for i := range a.Pages {
		if err := ctx.Err(); err != nil {
			return Artifact{}, err
		}
		p := &a.Pages[i]
		if len(p.Tables) == 0 {
			p.TableSpans = nil
			p.Images = nil
			p.Layouts = nil
			p.Continuation = nil
		}
		if i > 0 {
			linkTables(&a.Pages[i-1], p)
		}
		p.Start, p.End = 0, 0
		if p.Number <= prev || p.Number > maxPages || p.Blank && p.Text != "" {
			return Artifact{}, ErrFormat
		}
		prev = p.Number
		for _, r := range p.Regions {
			b := r.Box
			if len(b) != 4 || b[0] < 0 || b[1] < 0 || b[2] > 1 || b[3] > 1 || b[0] >= b[2] || b[1] >= b[3] {
				return Artifact{}, ErrFormat
			}
		}
		if p.Review {
			a.Review = append(a.Review, p.Number)
			continue
		}
		if strings.TrimSpace(p.Text) == "" {
			continue
		}
		if buf.Len() > 0 {
			buf.WriteString("\n\n")
			offset += 2
		}
		p.Start = offset
		buf.WriteString(p.Text)
		offset += utf8.RuneCountInString(p.Text)
		p.End = offset
		if buf.Len() > maxResult {
			return Artifact{}, ErrLimit
		}
	}
	a.Text = buf.String()
	if a.Text == "" && !a.HasDescriptions() {
		return a, ErrReview
	}
	return a, ctx.Err()
}
func local(ctx context.Context, format string, b []byte) ([]Page, error) {
	switch format {
	case "md", "txt", "markdown", "csv", "tsv", "json":
	default:
		return readLocal(ctx, format, b)
	}
	b = bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return nil, ErrFormat
	}
	if len(b) > maxResult {
		return nil, ErrLimit
	}
	p := Page{Number: 1, Text: string(b)}
	switch format {
	case "json":
		var err error
		p.Text, err = readJSON(b)
		if err != nil {
			return nil, err
		}
	case "csv", "tsv":
		r := csv.NewReader(bytes.NewReader(b))
		if format == "tsv" {
			r.Comma = '\t'
		}
		var rows [][]string
		var out strings.Builder
		var cells int
		for {
			row, e := r.Read()
			if errors.Is(e, io.EOF) {
				break
			}
			if e != nil {
				var parseError *csv.ParseError
				if errors.As(e, &parseError) {
					return nil, fmt.Errorf("第 %d 行表格格式错误: %w", parseError.Line, ErrFormat)
				}
				return nil, ErrFormat
			}
			start, _ := r.FieldPos(0)
			last, _ := r.FieldPos(len(row) - 1)
			p.RowLines = append(p.RowLines, [2]int{start, last + strings.Count(row[len(row)-1], "\n")})
			cells += len(row)
			if cells > 500000 {
				return nil, ErrLimit
			}
			rows = append(rows, row)
			out.WriteString("|")
			for _, v := range row {
				out.WriteString(" " + strings.ReplaceAll(strings.ReplaceAll(v, "|", "\\|"), "\n", "<br>") + " |")
			}
			out.WriteByte('\n')
			if len(rows) == 1 {
				out.WriteString("|" + strings.Repeat(" --- |", len(row)) + "\n")
			}
		}
		p.Text = out.String()
		p.Tables = [][][]string{rows}
	}
	return []Page{p}, nil
}
