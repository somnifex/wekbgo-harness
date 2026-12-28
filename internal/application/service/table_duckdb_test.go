//go:build duckdb && cgo

package service

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"github.com/xuri/excelize/v2"
)

type tableCleanup struct {
	interfaces.ResourceCleaner
	close types.CleanupFunc
}

func (c *tableCleanup) RegisterWithName(_ string, f types.CleanupFunc) { c.close = f }

func TestDuckDBExcelExtensions(t *testing.T) {
	if os.Getenv("WEKBGO_TEST_DUCKDB_ONLINE") != "1" {
		t.Skip("requires access to DuckDB's official extension repository")
	}
	// Load each mode in a new process. This verifies cold cache reuse and lets
	// Windows release the extension DLL handles before removing the directory.
	if os.Getenv("WEKBGO_TEST_DUCKDB_CHILD") == "" {
		t.Setenv("DUCKDB_EXTENSION_DIRECTORY", t.TempDir())
		t.Setenv("WEKBGO_TEST_DUCKDB_CHILD", "1")
		for _, skip := range []string{"false", "1", "true"} {
			t.Setenv("DUCKDB_SKIP_EXTENSION_LOAD", skip)
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDuckDBExcelExtensions$")
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "skip=%s: %s", skip, out)
		}
		return
	}
	temp := t.TempDir()
	for _, key := range []string{"TEMP", "TMP", "TMPDIR"} {
		t.Setenv(key, temp)
	}
	wb := excelize.NewFile()
	defer wb.Close()
	empty, err := wb.WriteToBuffer()
	require.NoError(t, err)
	_, err = wb.NewSheet("第二页")
	require.NoError(t, err)
	require.NoError(t, wb.SetCellValue("第二页", "A1", "忽略此页"))
	for cell, text := range map[string]string{"A1": "水位", "A2": "首行", "A3": strings.Repeat("长", 30000), "A4": "末行"} {
		require.NoError(t, wb.SetCellValue("Sheet1", cell, text))
	}
	buf, err := wb.WriteToBuffer()
	require.NoError(t, err)
	cleaner := &tableCleanup{}
	reader, err := openDuckTableReader(cleaner)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cleaner.close()) })
	require.Eventually(t, func() bool {
		var loaded int
		err := reader.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM duckdb_extensions() WHERE loaded AND extension_name IN ('excel', 'spatial')").Scan(&loaded)
		return err == nil && loaded == 2 && reader.excelReady.Load()
	}, time.Minute, 250*time.Millisecond, "expected excel and spatial extensions")
	sample, err := reader.sample(t.Context(), "xlsx", buf.Bytes())
	require.NoError(t, err)
	require.Equal(t, []string{"水位"}, sample.headers)
	require.Equal(t, 3, sample.count)
	require.Contains(t, sample.body.String(), "首行")
	require.NotContains(t, sample.body.String(), "末行")
	require.NotContains(t, sample.body.String(), "长")
	_, err = reader.sample(t.Context(), "xlsx", []byte("invalid"))
	require.Error(t, err)
	_, err = reader.sample(t.Context(), "xlsx", empty.Bytes())
	require.Error(t, err)
	entries, err := os.ReadDir(temp)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestDuckDBOfflineCSV(t *testing.T) {
	for _, skip := range []string{"1", "true"} {
		t.Run(skip, func(t *testing.T) {
			t.Setenv("WEKBGO_DUCKDB_ENABLED", "true")
			t.Setenv("DUCKDB_SKIP_EXTENSION_LOAD", skip)
			t.Setenv("DUCKDB_EXTENSION_DIRECTORY", t.TempDir())
			temp := t.TempDir()
			for _, key := range []string{"TEMP", "TMP", "TMPDIR"} {
				t.Setenv(key, temp)
			}
			cleaner := &tableCleanup{}
			read, err := newTableSampler(cleaner)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := cleaner.close(); err != nil {
					t.Error(err)
				}
			}()
			s, err := read(t.Context(), "csv", []byte("标题,数量\n西瓜,3\n苹果,2\n"))
			if err != nil || s.count != 2 || !strings.Contains(s.body.String(), "西瓜") {
				t.Fatal(s, err)
			}
			s, err = read(t.Context(), "csv", []byte("标题\n"+strings.Repeat("长", 30000)+"\n"))
			if err != nil || s.body.Len() != 0 || s.count != 1 {
				t.Fatal(err)
			}
			if _, err := read(t.Context(), "csv", []byte{0xff, 0xff, 0xff, 0xff}); err == nil {
				t.Fatal("invalid CSV accepted")
			}
			entries, err := os.ReadDir(temp)
			if err != nil || len(entries) > 0 {
				t.Fatal("temporary files", entries, err)
			}
		})
	}
}
