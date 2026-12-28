package service

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/shakinm/xlsReader/xls"
	"github.com/somnifex/wekbgo/internal/kbtools"
	"github.com/xuri/excelize/v2"
)

const (
	tableSampleRows  = 10
	tableSampleBytes = 256 << 10
)

type tableSampler func(context.Context, string, []byte) (*tableSample, error)

// Keep counting after the prompt fills. The first oversized row ends the sample.
type tableSample struct {
	headers   []string
	count     int
	body      strings.Builder
	remaining int
}

func (s *tableSample) add(ctx context.Context, values []string) {
	if s.headers == nil {
		s.headers = make([]string, len(values))
		for i, v := range values {
			name := strings.TrimSpace(v)
			if name == "" {
				name = fmt.Sprintf("col_%d", i+1)
			}
			s.headers[i] = name
		}
		s.remaining = kbtools.OutputBudget(ctx)
		return
	}
	s.count++
	if s.count > tableSampleRows || s.remaining <= 0 {
		return
	}
	title := ""
	if s.count == 1 {
		title = fmt.Sprintf("Sample data (first %d rows):\n", tableSampleRows)
	}
	row := make(map[string]string, len(s.headers))
	for i, name := range s.headers {
		v := ""
		if i < len(values) {
			v = values[i]
		}
		if len(v)+len(name) > tableSampleBytes {
			s.remaining = 0
			return
		}
		row[name] = v
	}
	line, err := json.Marshal(row)
	size := len(title) + len(line) + 1
	chars := utf8.RuneCountInString(title) + utf8.RuneCount(line) + 1
	if err != nil || chars > s.remaining || s.body.Len()+size > tableSampleBytes {
		s.remaining = 0
		return
	}
	s.body.WriteString(title)
	s.body.Write(line)
	s.body.WriteByte('\n')
	s.remaining -= chars
}

func (s *tableSample) describe() (string, string) {
	columns := kbtools.TruncateToolOutput(strings.Join(s.headers, ", "), kbtools.DefaultMaxToolOutput)
	return fmt.Sprintf("Columns (%d): %s\nTotal rows: %d", len(s.headers), columns, s.count), s.body.String()
}

func localTableSample(ctx context.Context, format string, raw []byte) (*tableSample, error) {
	s := &tableSample{}
	switch format {
	case "csv":
		r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))))
		r.FieldsPerRecord = -1
		r.ReuseRecord = true
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			row, err := r.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			s.add(ctx, row)
		}
	case "xlsx":
		f, err := excelize.OpenReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		sheets := f.GetSheetList()
		if len(sheets) == 0 {
			return nil, errors.New("workbook has no sheets")
		}
		rows, err := f.Rows(sheets[0])
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			row, err := rows.Columns()
			if err != nil {
				return nil, err
			}
			s.add(ctx, row)
		}
		if err := rows.Error(); err != nil {
			return nil, err
		}
	case "xls":
		if err := s.readXLS(ctx, raw); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported table format: %s", format)
	}
	if len(s.headers) == 0 {
		return nil, errors.New("table is empty")
	}
	return s, nil
}

func (s *tableSample) readXLS(ctx context.Context, raw []byte) (err error) {
	// The legacy XLS reader can panic on truncated binary records.
	defer func() {
		if recover() != nil {
			err = errors.New("invalid XLS workbook")
		}
	}()
	wb, err := xls.OpenReader(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	sheet, err := wb.GetSheet(0)
	if err != nil || sheet == nil {
		return errors.New("xls workbook has no sheets")
	}
	n := sheet.GetNumberRows()
	for i := 0; i < min(n, tableSampleRows+1); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, err := sheet.GetRow(i)
		if err != nil {
			return err
		}
		cols := row.GetCols()
		values := make([]string, len(cols))
		for j, c := range cols {
			values[j] = c.GetString()
		}
		s.add(ctx, values)
	}
	s.count = max(0, n-1)
	return nil
}
