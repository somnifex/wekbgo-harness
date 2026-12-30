package parser

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/somnifex/wekbgo/internal/harness/progress"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/utils"
)

func TestMinerUJobRecovery(t *testing.T) {
	utils.SetSSRFWhitelistFromRaw("127.0.0.1")
	t.Cleanup(func() { utils.SetSSRFWhitelistFromRaw("") })
	t.Setenv("WEKBGO_ROOT", t.TempDir())
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	entry, e := z.Create("markdown.md")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = entry.Write([]byte("校验记录")); e != nil {
		t.Fatal(e)
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	var uploads, polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/health":
			fmt.Fprint(w, `{"status":"ok","version":"4.0.0"}`)
		case "GET /v1/parse/jobs/job_a":
			polls.Add(1)
			fmt.Fprint(w, `{"job_id":"job_a","status":"completed","files":[{"status":"completed","output_files":{"zip":{"file_id":"z"}}}]}`)
		case "GET /v1/files/z/content":
			w.Write(archive.Bytes())
		default:
			uploads.Add(1)
			http.Error(w, "unexpected", 400)
		}
	}))
	defer server.Close()
	b := []byte("\x89PNG\r\n\x1a\n sample")
	o := Options{Mode: "mineru", MinerUMode: "self", Model: "fixture", Endpoint: server.URL, AllPages: true, AllowRemote: true, Key: "synthetic"}
	open := func() *checkpoints {
		c, err := openCheckpoints(t.Context(), fmt.Sprintf("jobs-png-%x", sha256.Sum256(b)), o)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := open()
	if err := c.SaveJob(t.Context(), docparser.MinerUJobReceipt{UploadID: "upload_a", FileID: "f", JobID: "job_a"}); err != nil {
		t.Fatal(err)
	}
	c.root.Close()
	revoked := o
	revoked.AllowRemote = false
	if _, err := Parse(t.Context(), "x.png", b, revoked); err == nil || polls.Load() != 0 {
		t.Fatal("恢复前须重新授权")
	}
	calls := 0
	ctx := progress.With(t.Context(), func(ev progress.Event) { calls += ev.Calls })
	a, err := Parse(ctx, "x.png", b, o)
	if err != nil || calls != 0 || !strings.HasSuffix(a.Text, "校验记录") || uploads.Load() != 0 || polls.Load() != 1 {
		t.Fatal(a, err, uploads.Load(), polls.Load())
	}
	c = open()
	defer c.root.Close()
	if r, err := c.LoadJob(); err != nil || r.JobID != "" {
		t.Fatal(r, err)
	}
}

func TestMinerURejectsInconsistentTask(t *testing.T) {
	utils.SetSSRFWhitelistFromRaw("127.0.0.1")
	t.Cleanup(func() { utils.SetSSRFWhitelistFromRaw("") })
	t.Setenv("WEKBGO_ROOT", t.TempDir())
	for _, state := range []string{"unknown", "failed", "canceled", "partial"} {
		t.Run(state, func(t *testing.T) {
			var creates, reads atomic.Int32
			service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/health":
					fmt.Fprint(w, `{"status":"ok","version":"4.1.0"}`)
				case "POST /v1/tasks":
					creates.Add(1)
					fmt.Fprintf(w, `{"task_id":"a","status":%q,"files":[{"file_id":"x","status":"completed"}]}`, state)
				case "POST /v1/tasks/a/cancel":
					w.WriteHeader(204)
				default:
					reads.Add(1)
					http.Error(w, "unexpected", 400)
				}
			}))
			defer service.Close()
			calls := 0
			ctx := progress.With(t.Context(), func(ev progress.Event) { calls += ev.Calls })
			_, err := Parse(ctx, "x.png", []byte("\x89PNG\r\n\x1a\n sample"), Options{Mode: "mineru", MinerUMode: "self", Endpoint: service.URL, AllPages: true, AllowRemote: true})
			if err == nil || calls != 1 || creates.Load() != 1 || reads.Load() != 0 {
				t.Fatal(err, creates.Load(), reads.Load())
			}
		})
	}
}
