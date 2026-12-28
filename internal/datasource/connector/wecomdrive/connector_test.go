package wecomdrive

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/datasource"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
)

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(req *http.Request) (*http.Response, error) { return t(req) }
func reply(code int, data any) (*http.Response, error) {
	raw, _ := json.Marshal(data)
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
}
func respond(g gateway) (*http.Response, error) {
	raw, _ := json.Marshal(g)
	return reply(200, response{Results: string(raw)})
}
func fakeAPI(t *testing.T, serve transport) *client {
	api := open("demo", "sample")
	api.window = &requestWindow{}
	api.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "qyapi.weixin.qq.com", req.URL.Host)
		if req.URL.Path == "/cgi-bin/aibot/cli/get_cli_config" {
			return reply(200, response{Token: "new"})
		}
		require.Equal(t, "Bearer new", req.Header.Get("Authorization"))
		return serve(req)
	})
	return api
}
func TestDrivePollingRetainsHandle(t *testing.T) {
	count := 0
	api := fakeAPI(t, func(r *http.Request) (*http.Response, error) {
		count++
		if count == 1 {
			return respond(gateway{TaskID: "job", Mode: 1})
		}
		require.Equal(t, "job", r.Header.Get("X-Long-Poll-TaskId"))
		switch count {
		case 2:
			return reply(200, map[string]int{"errcode": 853004})
		case 3:
			return reply(429, nil)
		}
		return reply(200, response{Results: `{"long_task_poll":{"done":true},"result":"{\"content\":\"ok\"}"}`})
	})
	content, err := api.read(context.Background(), entry{DocID: "a", Type: "doc"})
	require.NoError(t, err)
	require.Equal(t, "ok", string(content))
	require.Equal(t, 4, count)
}
func TestDriveCompleteContentOnly(t *testing.T) {
	_, err := (download{Path: json.RawMessage(`{"content":"YQ=="}`)}).decode(true, 2, 3)
	require.Error(t, err)
	_, err = (download{Content: "hello"}).decode(false, 0, 3)
	require.ErrorIs(t, err, tooLarge)
	api := fakeAPI(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/cli/smartsheet/get" {
			return respond(gateway{Result: `{"sheets":[{"sheet_id":"s"}]}`})
		}
		return respond(gateway{Result: `{"records":[{"values":{"k":"a"}}],"has_more":true,"next_cursor":"duplicate"}`})
	})
	data, err := api.read(context.Background(), entry{Type: "smartsheet", DocID: "doc"})
	require.Error(t, err)
	require.Empty(t, data)
}
func TestDrivePacing(t *testing.T) {
	gate := requestWindow{interval: time.Minute}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	require.NoError(t, gate.acquire(ctx, "a"))
	require.NoError(t, gate.acquire(ctx, "b"))
	require.ErrorIs(t, gate.acquire(ctx, "a"), context.DeadlineExceeded)
	calls := 0
	api := fakeAPI(t, func(r *http.Request) (*http.Response, error) { calls++; return reply(403, nil) })
	_, _, err := api.list(context.Background(), "", "", "", 20)
	require.ErrorIs(t, err, datasource.ErrInvalidCredentials)
	require.Equal(t, 1, calls)
}

func TestDriveSharedCooldown(t *testing.T) {
	window := requestWindow{cooldown: time.Minute}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- window.do(ctx, "busy", func() error { return datasource.ErrRateLimited })
	}()
	require.Eventually(t, func() bool {
		window.mu.Lock()
		defer window.mu.Unlock()
		return time.Until(window.due["busy"]) > time.Second
	}, time.Second, time.Millisecond)
	wait, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	require.NoError(t, window.acquire(wait, "other"))
	require.ErrorIs(t, window.acquire(wait, "busy"), context.DeadlineExceeded)
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("rate-limited request did not stop on cancellation")
	}
	for _, failure := range []error{io.ErrUnexpectedEOF, datasource.ErrInvalidCredentials} {
		check, finish := context.WithTimeout(t.Context(), time.Second)
		err := window.do(check, "other", func() error { return failure })
		require.ErrorIs(t, err, failure)
		require.NoError(t, window.acquire(check, "other"))
		finish()
	}
}

type recorder struct {
	buffer
	saved  *types.SyncCursor
	reject bool
}

func (r *recorder) Checkpoint(_ context.Context, cursor *types.SyncCursor) error {
	raw, _ := cursor.ToJSON()
	return json.Unmarshal(raw, &r.saved)
}
func (r *recorder) Emit(ctx context.Context, item types.FetchedItem) error {
	if r.reject {
		return datasource.ErrItemIngestFailed
	}
	return r.buffer.Emit(ctx, item)
}
func TestDriveResumeAndReject(t *testing.T) {
	limited := true
	api := fakeAPI(t, func(r *http.Request) (*http.Response, error) {
		req, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/cli/disk/files/list":
			if !strings.Contains(string(req), "cursor") {
				return respond(gateway{Result: `{"files":[{"id":"one","folder_id":"root","type":"file","file_name":"a.txt"}],"has_more":true,"next_cursor":"page2"}`})
			}
			if limited {
				return respond(gateway{Result: `{"error":{"code":850005}}`})
			}
			return respond(gateway{Result: `{"files":[{"id":"two","folder_id":"root","type":"file","file_name":"b.txt"}]}`})
		case "/cli/disk/files/download":
			return respond(gateway{Result: `{"content":"hello"}`})
		default:
			t.Fatal(r.URL.Path)
			return nil, errors.New("unexpected request")
		}
	})
	c := Connector{newClient: func(string, string) *client { return api }}
	cfg := &types.DataSourceConfig{ResourceIDs: []string{"space:root", "file:one"}, Credentials: map[string]any{"bot_id": "demo", "bot_secret": "sample"}}
	h := &recorder{}
	ctx := context.Background()
	_, err := c.FetchStream(ctx, cfg, nil, h)
	require.ErrorIs(t, err, datasource.ErrRateLimited)
	require.Len(t, h.items, 1)
	require.NotNil(t, h.saved)
	limited = false
	h.reject = true
	cur, err := c.FetchStream(ctx, cfg, h.saved, h)
	require.NoError(t, err)
	require.Len(t, h.items, 1)
	h.reject = false
	_, err = c.FetchStream(ctx, cfg, cur, h)
	require.NoError(t, err)
	require.Len(t, h.items, 2)
	require.Equal(t, "wecom_drive:two", h.items[1].ExternalID)
}
