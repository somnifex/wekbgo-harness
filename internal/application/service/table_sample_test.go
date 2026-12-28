package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/somnifex/wekbgo/internal/kbtools"
	"github.com/somnifex/wekbgo/internal/models/chat"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/xuri/excelize/v2"
)

func TestTableSampleBudget(t *testing.T) {
	ctx := t.Context()
	render := func(limit int, val string) string {
		s := &tableSample{}
		s.add(kbtools.WithOutputBudget(ctx, limit), []string{"中文"})
		s.add(ctx, []string{val})
		_, text := s.describe()
		return text
	}
	val := "中\n\"\\"
	expected := "Sample data (first 10 rows):\n{\"中文\":\"中\\n\\\"\\\\\"}\n"
	n := utf8.RuneCountInString(expected)
	if render(n, val) != expected || render(n-1, val) != "" {
		t.Fatal("sample rune boundary")
	}
	v := strings.Repeat("a", tableSampleBytes-len(render(tableSampleBytes, "")))
	if len(render(tableSampleBytes, v)) != tableSampleBytes || render(tableSampleBytes+1, v+"a") != "" {
		t.Fatal("sample byte boundary")
	}
	s, err := localTableSample(ctx, "csv", []byte("标题\n好\n"+strings.Repeat("大", 30000)+"\n末\n"))
	if err != nil || s.count != 3 || !strings.Contains(s.body.String(), "好") || strings.ContainsAny(s.body.String(), "末大") {
		t.Fatalf("sample: %v %v", s, err)
	}
	s, err = localTableSample(ctx, "csv", []byte("标题\n"+strings.Repeat("好\n", 100)))
	if err != nil || s.count != 100 || strings.Count(s.body.String(), "好") != 10 {
		t.Fatal("row bound", err)
	}
	for format, raw := range map[string]string{"csv": "a,b\n1,\"broken", "xlsx": "invalid", "xls": "bad"} {
		if _, err := localTableSample(ctx, format, []byte(raw)); err == nil {
			t.Errorf("accepted damaged %s", format)
		}
	}
	if _, err := localTableSample(ctx, "csv", nil); err == nil {
		t.Fatal("accepted empty csv")
	}
}

type tableChat = chat.Chat

type tablePromptRecorder struct {
	tableChat
	prompts []string
}

func (m *tablePromptRecorder) Chat(_ context.Context, messages []chat.Message, _ *chat.ChatOptions) (*types.ChatResponse, error) {
	m.prompts = append(m.prompts, messages[0].Content)
	return &types.ChatResponse{Content: "摘要"}, nil
}

func TestTableSamplePrompts(t *testing.T) {
	ctx := t.Context()
	s, err := localTableSample(ctx, "csv", []byte("标题\n"+strings.Repeat("大", 30000)+"\n后续\n"))
	if err != nil {
		t.Fatal(err)
	}
	schema, body := s.describe()
	svc := &DataTableSummaryService{}
	model := &tablePromptRecorder{}
	table, err := svc.generateTableDescription(ctx, model, dataTableSummaryTableName, schema, body, "")
	if err != nil {
		t.Fatal(err)
	}
	cols, err := svc.generateColumnDescriptions(ctx, model, dataTableSummaryTableName, schema, body, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(model.prompts) != 2 || len(svc.buildChunks(&extractionResources{knowledge: &types.Knowledge{}}, table, cols)) != 2 {
		t.Fatal("both blocks required")
	}
	for _, p := range model.prompts {
		if !strings.Contains(p, "标题") || !strings.Contains(p, "Total rows: 2") || strings.Contains(p, "大") || strings.Contains(p, "Sample data (") {
			t.Fatal("wrong prompt")
		}
	}
}

func TestDuckDBDisabledAndLocalFallback(t *testing.T) {
	t.Setenv("WEKBGO_DUCKDB_ENABLED", "false")
	sample, err := newTableSampler(nil)
	if err != nil {
		t.Fatal(err)
	}
	wb := excelize.NewFile()
	defer wb.Close()
	if _, err := wb.NewSheet("第二页"); err != nil {
		t.Fatal(err)
	}
	for cell, value := range map[string]string{"A1": "标题", "A2": "首行"} {
		if err := wb.SetCellValue("Sheet1", cell, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := wb.SetCellValue("第二页", "A1", "跳过"); err != nil {
		t.Fatal(err)
	}
	buf, err := wb.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	for _, read := range []tableSampler{sample, (&duckTableReader{}).sample} {
		s, err := read(t.Context(), "xlsx", buf.Bytes())
		if err != nil || s.count != 1 || !strings.Contains(s.body.String(), "首行") {
			t.Fatal(err)
		}
		if _, err := read(t.Context(), "xls", []byte("bad")); err == nil {
			t.Fatal("bad XLS")
		}
	}
}

func TestDuckDBPrepare(t *testing.T) {
	if duckDBStartupBudget != 30*time.Second {
		t.Fatal("startup budget")
	}
	r := &duckTableReader{}
	var calls []string
	stop := r.prepare(true, time.Second, func(_ context.Context, cmd string) error { calls = append(calls, cmd); return errors.New("missing") })
	stop()
	if !slices.Equal(calls, []string{"LOAD excel", "LOAD spatial"}) || r.excelReady.Load() {
		t.Fatal(calls)
	}
	calls = nil
	started := make(chan struct{})
	stop = r.prepare(false, 5*time.Millisecond, func(ctx context.Context, cmd string) error {
		calls = append(calls, cmd)
		if cmd == "INSTALL spatial" {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	})
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("background worker stopped early")
	}
	stop()
	if !r.excelReady.Load() || !slices.Equal(calls, []string{"INSTALL excel", "LOAD excel", "INSTALL spatial"}) {
		t.Fatal(calls)
	}
}
