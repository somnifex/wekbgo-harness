package handler

import (
	"github.com/gin-gonic/gin"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestModelGovernanceRejectPlatform(t *testing.T) {
	for _, principal := range []types.Principal{{Type: types.PrincipalAPIPlatform, ID: "key"}, {Type: types.PrincipalAPIExternalUser, ID: "external"}} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest("GET", "/", nil)
		ctx.Request = req.WithContext(types.WithPrincipal(req.Context(), principal))
		(&ModelHandler{}).ModelPolicy(ctx)
		require.Equal(t, 403, rec.Code)
	}
}
func TestVisionProbeRequiresCompleteAnswer(t *testing.T) {
	for _, r := range []*types.ChatResponse{nil, {FinishReason: "stop", ReasoningContent: "thinking"}, {Content: "<think>only</think>", FinishReason: "stop"}, {Content: "red", FinishReason: "length"}, {Content: "red", FinishReason: "incomplete"}} {
		require.False(t, validVisionProbe(r))
	}
	require.True(t, validVisionProbe(&types.ChatResponse{Content: "red", FinishReason: "stop"}))
}
