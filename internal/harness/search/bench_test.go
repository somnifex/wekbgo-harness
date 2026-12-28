package search

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

// BenchmarkHybrid records one serial, offline run. Use -benchtime=100x -count=2
// to compare percentiles across runs. Reopen excludes a full OS page cache flush.
func BenchmarkHybrid(b *testing.B) {
	b.Setenv("WEKBGO_EMBEDDING_PROVIDER", "local")
	b.Setenv("WEKBGO_EMBEDDING_PACKAGE", "")
	b.Setenv("WEKBGO_RERANK_URL", "")
	dir := b.TempDir()
	file := filepath.Join(dir, "index.sqlite")
	ctx := b.Context()
	check := func(err error) {
		if err != nil {
			b.Fatal(err)
		}
	}
	start := time.Now()
	x, e := Open(file)
	check(e)
	docs := evaluationCorpus()
	check(x.Rebuild(ctx, docs))
	build := time.Since(start)
	docs[0].Revision = "2"
	docs[0].Pages[0].Text += " 已完成检查。"
	start = time.Now()
	check(x.Upsert(ctx, docs[0]))
	update := time.Since(start)
	disk := func() int64 {
		var size int64
		entries, e := os.ReadDir(dir)
		check(e)
		for _, entry := range entries {
			info, e := entry.Info()
			check(e)
			size += info.Size()
		}
		return size
	}
	initialBytes := disk()
	// Sample the database, WAL and shared memory while both generations coexist.
	stop, sampled := make(chan struct{}), make(chan int64, 1)
	go func() {
		peak := initialBytes
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				sampled <- peak
				return
			case <-ticker.C:
				var size int64
				for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
					if st, err := os.Stat(file + suffix); err == nil {
						size += st.Size()
					}
				}
				peak = max(peak, size)
			}
		}
	}()
	err := x.Rebuild(ctx, docs)
	close(stop)
	peak := <-sampled
	check(err)
	rebuildBytes := disk()
	check(x.Close())
	start = time.Now()
	x, e = Open(file)
	check(e)
	defer x.Close()
	queries := []string{"离心泵", "年度培训", "压力表", "FlushMetrics", "数据库备份"}
	lookup := func(q string) {
		res, e := x.Search(ctx, Query{Query: q})
		check(e)
		if len(res.Results) == 0 {
			b.Fatal("查询未命中")
		}
	}
	lookup(queries[0])
	reopen := time.Since(start)
	times := make([]time.Duration, b.N)
	b.ReportAllocs()
	b.ResetTimer()
	for i := range times {
		start = time.Now()
		lookup(queries[i%len(queries)])
		times[i] = time.Since(start)
	}
	b.StopTimer()
	b.Logf("%s %s/%s model=%s docs=%d concurrency=1 samples=%v", runtime.Version(), runtime.GOOS, runtime.GOARCH, x.m.name, len(docs), times[:min(100, len(times))])
	slices.Sort(times)
	for _, p := range []int{50, 95} {
		name := "p50-us"
		if p == 95 {
			name = "p95-us"
		}
		b.ReportMetric(float64(times[(p*len(times)-1)/100].Microseconds()), name)
	}
	b.ReportMetric(float64(build.Microseconds()), "build-us")
	b.ReportMetric(float64(update.Microseconds()), "update-us")
	b.ReportMetric(float64(reopen.Microseconds()), "reopen-query-us")
	b.ReportMetric(float64(initialBytes), "initial-B")
	b.ReportMetric(float64(rebuildBytes), "rebuilt-B")
	b.ReportMetric(float64(max(peak, rebuildBytes)), "peak-B")
}
