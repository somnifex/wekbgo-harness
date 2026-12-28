package docparser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
)

// Exercise the public reader, including upload, protocol negotiation, polling
// and artifact download. Only the remote MinerU endpoints are simulated.
func readMinerUArchive(t *testing.T, route string, artifact []byte) (*types.ReadResult, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := &types.ReadRequest{FileName: "report.pdf", FileType: "pdf", FileContent: testPDF(5)}
	if route == "Cloud" {
		var downloads atomic.Int32
		reader, uploads := mockCloudArtifact(t, func(w http.ResponseWriter, _ *http.Request) {
			downloads.Add(1)
			w.Header().Set("Content-Type", "application/zip")
			w.(http.Flusher).Flush() // A streaming response has no declared length.
			_, _ = w.Write(artifact)
		})
		reader.apiKey = "server-key"
		result, err := reader.Read(ctx, req)
		require.EqualValues(t, 1, uploads.Load())
		require.EqualValues(t, 1, downloads.Load())
		return result, err
	}
	jobs := &fakeMinerUV1{t: t, apiKey: "server-key", zipData: artifact}
	tasks := &fakeMinerUTasks{t: t, zipData: artifact}
	handler := jobs.handler()
	if route == "Tasks" {
		handler = tasks.handler()
	}
	server := httptest.NewServer(handler)
	reader := NewMinerUReader(map[string]string{"mineru_endpoint": server.URL, "mineru_server_api_key": "server-key"})
	result, err := reader.Read(ctx, req)
	server.Close()
	if route == "Tasks" {
		require.Equal(t, req.FileContent, tasks.uploaded)
		require.Equal(t, 1, tasks.downloads)
		require.Empty(t, tasks.unexpected)
	} else {
		require.Equal(t, req.FileContent, jobs.uploaded)
		require.Equal(t, 1, jobs.downloadCalls)
	}
	return result, err
}

func TestMinerUReaderArchiveBudgets(t *testing.T) {
	allowLoopbackSSRF(t)
	// Use the same single-part cloud request whether qpdf is installed or not.
	t.Setenv("PATH", t.TempDir())
	const markdown = "设备验收合格\n\n![](large.png) ![](a.png) ![](a.png) ![](b.png)"
	const legacy = `[{"type":"text","text":"设备验收合格","page_idx":1,"bbox":[100,200,900,300]}]`
	const entryLimit = 128
	artifact := buildMinerUZip(t, map[string]string{
		"full.md":                  markdown,
		"large.png":                strings.Repeat("p", entryLimit+1),
		"a.png":                    "abc",
		"b.png":                    "1234",
		"middle_json.json":         middleFixture,
		"report_content_list.json": legacy,
	})
	for _, route := range []string{"Cloud", "Jobs", "Tasks"} {
		t.Run(route, func(t *testing.T) {
			t.Setenv(mineruMaxZipBytesEnv, strconv.Itoa(len(artifact)))
			t.Setenv(mineruMaxZipEntryBytesEnv, strconv.Itoa(entryLimit))
			t.Setenv(mineruMaxImageBytesEnv, "7")
			t.Run("exact_layout_and_image", func(t *testing.T) {
				t.Setenv(mineruMaxZipEntryBytesEnv, strconv.Itoa(len(middleFixture)))
				t.Setenv(mineruMaxImageBytesEnv, strconv.Itoa(entryLimit+1+7))
				result, err := readMinerUArchive(t, route, artifact)
				require.NoError(t, err)
				require.Empty(t, result.Error)
				require.Len(t, result.ImageRefs, 3)
				require.Len(t, result.ImageRefs[0].ImageData, entryLimit+1)
				require.NotEmpty(t, result.SourceBlocks)
				require.Equal(t, 5, result.SourceBlocks[0].Locator.Page)
			})
			t.Run("exact_download_and_total", func(t *testing.T) {
				result, err := readMinerUArchive(t, route, artifact)
				require.NoError(t, err)
				require.Empty(t, result.Error)
				require.Equal(t, markdown, result.MarkdownContent)
				require.Len(t, result.ImageRefs, 2)
				require.Equal(t, []byte("abc"), result.ImageRefs[0].ImageData)
				require.Equal(t, []byte("1234"), result.ImageRefs[1].ImageData)
				// The valid but oversized MiddleJson points at page 5. Page 2
				// and this box come from the compact legacy layout instead.
				require.Len(t, result.SourceBlocks, 1)
				require.Equal(t, 2, result.SourceBlocks[0].Locator.Page)
				require.Equal(t, []float64{.1, .2, .9, .3}, result.SourceBlocks[0].Locator.BBox)
			})
			for _, tc := range []struct {
				name, key string
				limit     int
			}{
				{"download_over_by_one", mineruMaxZipBytesEnv, len(artifact) - 1},
				{"markdown_over_by_one", mineruMaxZipEntryBytesEnv, len(markdown) - 1},
				{"image_total_over_by_one", mineruMaxImageBytesEnv, 6},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Setenv(tc.key, strconv.Itoa(tc.limit))
					result, err := readMinerUArchive(t, route, artifact)
					require.ErrorIs(t, err, errResultPackageTooLarge)
					require.ErrorContains(t, err, tc.key)
					require.Nil(t, result, "never publish a partial package")
				})
			}
		})
	}
}

func TestMinerUEntryBudgetDoesNotChangeCSV(t *testing.T) {
	for _, value := range []string{" ", "0", "-1", "9223372036854775808"} {
		t.Setenv(mineruMaxZipEntryBytesEnv, value)
		require.Equal(t, int64(maxZipEntryBytes), minerUMaxZipEntryBytes())
	}
	t.Setenv(mineruMaxZipEntryBytesEnv, "1")
	md, err := csvToMarkdown([]byte("name,qty\nsample,2\n"))
	require.NoError(t, err)
	require.Contains(t, md, "sample")
}
