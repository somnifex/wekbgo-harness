package service

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/database"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/utils"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Fail the first post-process delivery after the last image completes.
type imageWorkflowQueue struct {
	tasks  []*asynq.Task
	failed bool
}

func (q *imageWorkflowQueue) Enqueue(task *asynq.Task, _ ...asynq.Option) (*asynq.TaskInfo, error) {
	if task.Type() == types.TypeKnowledgePostProcess && !q.failed {
		q.failed = true
		return nil, errors.New("post-process queue unavailable")
	}
	q.tasks = append(q.tasks, task)
	return &asynq.TaskInfo{}, nil
}

func TestRequiredImageWorkflowSQLite(t *testing.T) {
	t.Setenv("SSRF_WHITELIST", "127.0.0.1")
	utils.ResetSSRFWhitelistForTest()
	t.Cleanup(utils.ResetSSRFWhitelistForTest)
	t.Setenv("SYSTEM_AES_KEY", "0123456789abcdef0123456789abcdef")
	var scan bytes.Buffer
	require.NoError(t, png.Encode(&scan, image.NewGray(image.Rect(0, 0, 32, 32))))
	for _, tc := range []struct {
		protocol         api.API
		endpoint, answer string
	}{
		{api.APIOpenAICompletions, "/chat/completions", `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`},
		{api.APIOpenAIResponses, "/responses", `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`},
		{api.APIAnthropicMessages, "/messages", `{"type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`},
		{api.APIGoogleGenerativeAI, ":generateContent", `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`},
	} {
		t.Run(string(tc.protocol), func(t *testing.T) {
			var downloads, requests, texts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/empty.png":
					return
				case "/scan.png":
					if downloads.Add(1) == 1 {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					w.Header().Set("Content-Type", "image/png")
					_, _ = w.Write(scan.Bytes())
					return
				}
				if !strings.HasSuffix(r.URL.Path, tc.endpoint) || r.Method != http.MethodPost {
					t.Errorf("unexpected model route %s %s", r.Method, r.URL.Path)
				}
				requests.Add(1)
				data, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				if bytes.Contains(data, []byte("iVBOR")) || bytes.Contains(data, []byte("/9j/")) {
					http.Error(w, "unsupported image", http.StatusBadRequest)
					return
				}
				texts.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.answer)
			}))
			defer server.Close()
			db, closeDB, err := database.OpenSQLite(filepath.Join(t.TempDir(), "images.db"), false, true, &gorm.Config{})
			require.NoError(t, err)
			defer closeDB()
			ctx := t.Context()
			channel := types.ModelChannel{Name: "fixture", Provider: "generic", Source: types.ModelSourceRemote, BaseURL: server.URL, Status: "active", Secrets: types.ChannelSecrets{APIKey: "test-only"}}
			require.NoError(t, db.Create(&channel).Error)
			model := types.Model{Name: "vision", ChannelID: channel.ID, Source: types.ModelSourceRemote, Type: types.ModelTypeVLLM, Status: types.ModelStatusActive,
				Parameters: types.ModelParameters{Spec: &types.ModelSpecOverride{API: string(tc.protocol)}}}
			repo := repository.NewModelRepository(db)
			require.NoError(t, repo.Create(ctx, &model))
			kb := types.KnowledgeBase{ID: uuid.NewString(), Name: "images", Type: "document", VLMConfig: types.VLMConfig{Enabled: true, ModelID: model.ID}}
			kb.ImageProcessingConfig.ImagePipelineParams = map[string]any{types.SlotKey("default", ImageOCRSwitchKey): false}
			require.NoError(t, db.Create(&kb).Error)
			doc := types.Knowledge{ID: uuid.NewString(), KnowledgeBaseID: kb.ID, Title: "images", Type: "file", FileType: "md", ParseStatus: types.ParseStatusProcessing, EnableStatus: "enabled"}
			require.NoError(t, db.Create(&doc).Error)
			tracker := NewSpanTracker(repository.NewKnowledgeSpanRepository(db))
			_, attempt, err := tracker.OpenAttempt(ctx, doc.ID, "")
			require.NoError(t, err)
			require.Positive(t, attempt)
			ctx = withAttempt(ctx, attempt)
			opts := ProcessChunksOptions{EnableMultimodel: true, StoredImages: []docparser.StoredImage{{ServingURL: server.URL + "/empty.png"}, {ServingURL: server.URL + "/scan.png"}}}
			require.NoError(t, registerDocumentWork(ctx, db, &kb, &doc, nil, opts, false))
			q := &imageWorkflowQueue{}
			dispatcher := knowledgeService{db: db, task: q}
			dispatcher.dispatchDocumentWork(ctx, doc.ID)
			require.Len(t, q.tasks, 2)
			models := NewModelService(nil, repo, repository.NewModelChannelRepository(db), nil, nil)
			handler := ImageMultimodalService{
				db: db, modelService: models, spanTracker: tracker,
				kbService:     &knowledgeBaseService{repo: repository.NewKnowledgeBaseRepository(db)},
				knowledgeRepo: repository.NewKnowledgeRepository(db),
			}
			check := func(states ...string) {
				t.Helper()
				var got []string
				require.NoError(t, db.Model(&types.TaskPendingOp{}).Where("scope_id=?", doc.ID).Order("id").Pluck("op", &got).Error)
				require.Equal(t, states, got)
			}
			check("waiting", "sent", "sent")
			require.ErrorIs(t, handler.Handle(ctx, q.tasks[0]), asynq.SkipRetry)
			check("waiting", "failed", "sent")
			require.NoError(t, repo.UpdateStatus(ctx, model.ID, "disabled"))
			last := q.tasks[1]
			require.ErrorContains(t, handler.Handle(ctx, last), "available model")
			require.Zero(t, downloads.Load())
			require.NoError(t, repo.UpdateStatus(ctx, model.ID, types.ModelStatusActive))
			err = handler.Handle(ctx, last)
			require.ErrorContains(t, err, "503")
			require.NotErrorIs(t, err, asynq.SkipRetry)
			check("waiting", "failed", "sent")
			require.Zero(t, requests.Load())
			require.ErrorIs(t, handler.Handle(ctx, last), asynq.SkipRetry)
			check("ready", "failed", "failed")
			dispatcher.dispatchDocumentWork(ctx, doc.ID)
			require.True(t, q.failed)
			check("ready", "failed", "failed")
			require.NoError(t, handler.Handle(ctx, last))
			dispatcher.dispatchDocumentWork(ctx, doc.ID)
			dispatcher.dispatchDocumentWork(ctx, doc.ID)
			check("sent", "failed", "failed")
			require.Len(t, q.tasks, 3)
			require.Equal(t, types.TypeKnowledgePostProcess, q.tasks[2].Type())
			var post types.KnowledgePostProcessPayload
			require.NoError(t, json.Unmarshal(q.tasks[2].Payload(), &post))
			require.Equal(t, attempt, post.Attempt)
			require.Equal(t, doc.ID, post.KnowledgeID)
			require.EqualValues(t, 2, post.ClaimEpoch)
			require.EqualValues(t, 1, requests.Load())
			require.Zero(t, texts.Load())
			var count int64
			require.NoError(t, db.Model(&types.Chunk{}).Where("knowledge_id=?", doc.ID).Count(&count).Error)
			require.Zero(t, count)

			// A duplicate delivery after a reparse must leave the new fan-in intact.
			_, next, err := tracker.OpenAttempt(ctx, doc.ID, "")
			require.NoError(t, err)
			require.Greater(t, next, attempt)
			ctx = withAttempt(ctx, next)
			require.NoError(t, registerDocumentWork(ctx, db, &kb, &doc, nil, opts, false))
			dispatcher.dispatchDocumentWork(ctx, doc.ID)
			require.NoError(t, handler.Handle(ctx, last))
			check("sent", "failed", "failed", "waiting", "sent", "sent")
			require.EqualValues(t, 2, downloads.Load())
			require.EqualValues(t, 1, requests.Load())

			// Optional chat images may fall back to text. A plain probe needs one request.
			client, err := models.GetChatModel(ctx, model.ID)
			require.NoError(t, err)
			messages := []api.Message{{Role: "user", MultiContent: []api.MessageContentPart{
				{Type: "text", Text: "probe"},
				{Type: "image_url", ImageURL: &api.ImageURL{URL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(scan.Bytes())}},
			}}}
			response, err := client.Chat(ctx, messages, &api.Options{})
			require.NoError(t, err)
			require.Equal(t, "ok", response.Content)
			require.EqualValues(t, 3, requests.Load())
			require.EqualValues(t, 1, texts.Load())
			v, err := models.GetVLMModel(ctx, model.ID)
			require.NoError(t, err)
			_, err = v.Predict(ctx, [][]byte{nil}, "probe")
			require.Error(t, err)
			require.EqualValues(t, 3, requests.Load())
			answer, err := v.Predict(ctx, nil, "probe")
			require.NoError(t, err)
			require.Equal(t, "ok", answer)
			require.EqualValues(t, 4, requests.Load())
			require.EqualValues(t, 2, texts.Load())
		})
	}
}
