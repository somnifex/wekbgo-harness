package service

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/somnifex/wekbgo/internal/database"
	"github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/models/chat"
	"github.com/somnifex/wekbgo/internal/models/governance"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/somnifex/wekbgo/internal/utils"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

type fallbackRepo struct {
	interfaces.ModelRepository
	base string
}

func (r fallbackRepo) GetByID(_ context.Context, id string) (*types.Model, error) {
	return &types.Model{ID: id, Name: id, Type: types.ModelTypeKnowledgeQA, Status: types.ModelStatusActive, Source: types.ModelSourceRemote, ChannelID: id, Channel: &types.ModelChannel{ID: id, Status: "active"}, Parameters: types.ModelParameters{Provider: "generic", BaseURL: r.base}}, nil
}
func TestModelFallbackBillsActualRequests(t *testing.T) {
	t.Setenv("SSRF_WHITELIST", "127.0.0.1")
	utils.ResetSSRFWhitelistForTest()
	t.Cleanup(utils.ResetSSRFWhitelistForTest)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if body.Model == "primary" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if body.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, `data: {"choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`)
			fmt.Fprint(w, "\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`)
	}))
	defer srv.Close()
	db, closeDB, err := database.OpenSQLite(filepath.Join(t.TempDir(), "governed.db"), false, true, &gorm.Config{})
	require.NoError(t, err)
	defer closeDB()
	ctx := context.Background()
	ledger := governance.New(db)
	p, err := ledger.Policy(ctx)
	require.NoError(t, err)
	p.Fallbacks["primary"] = []string{"secondary"}
	_, err = ledger.Update(ctx, p)
	require.NoError(t, err)
	svc := NewGovernedModelService(nil, fallbackRepo{base: srv.URL}, nil, nil, nil, ledger)
	client, err := svc.GetChatModel(ctx, "primary")
	require.NoError(t, err)
	msg := []chat.Message{{Role: "user", Content: "hi"}}
	res, err := client.Chat(ctx, msg, &api.Options{MaxTokens: 10})
	require.NoError(t, err)
	require.Equal(t, "secondary", res.EffectiveModelID)
	require.Equal(t, "secondary", res.EffectiveModelName)
	stream, err := client.ChatStream(ctx, msg, &api.Options{MaxTokens: 10})
	require.NoError(t, err)
	var text string
	for part := range stream {
		text += part.Content
	}
	require.Equal(t, "answer", text)
	_, err = client.Chat(api.WithScope(ctx, api.ModelScope{Source: "debug"}), msg, nil)
	require.Error(t, err)
	report, err := ledger.Report(ctx, "", "", 100)
	require.NoError(t, err)
	require.Len(t, report.Recent, 5)
	require.Len(t, report.Models, 2)
	require.EqualValues(t, 3, report.Models[0].Calls)
	require.EqualValues(t, 2, report.Models[1].Calls)
	require.EqualValues(t, 6, report.Models[1].Tokens)
}
