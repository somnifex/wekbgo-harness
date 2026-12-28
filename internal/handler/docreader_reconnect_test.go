package handler

import (
	"context"
	"github.com/gin-gonic/gin"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/somnifex/wekbgo/internal/utils"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type docReaderSettings struct {
	interfaces.SystemSettingRepository
}

func (docReaderSettings) Get(context.Context, string) (*types.SystemSetting, error) { return nil, nil }

type docReaderAudit struct {
	interfaces.AuditLogService
	entries []*types.AuditLog
}

func (a *docReaderAudit) Log(_ context.Context, entry *types.AuditLog) error {
	a.entries = append(a.entries, entry)
	return nil
}
func TestDocReaderInitialDisconnectedList(t *testing.T) {
	t.Setenv("DOCREADER_ADDR", "reader.example:443/root/")
	t.Setenv("DOCREADER_TRANSPORT", "https")
	h := &SystemHandler{settings: docReaderSettings{}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("GET", "/system/parser-engines", nil)
	h.ListParserEngines(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"docreader_addr":"https://reader.example:443/root"`)
	require.Contains(t, rec.Body.String(), `"docreader_transport":"https"`)
	require.Contains(t, rec.Body.String(), `"connected":false`)
}

func TestDocReaderReconnectPermissionsAndAudit(t *testing.T) {
	t.Setenv("SSRF_WHITELIST", "127.0.0.1")
	utils.ResetSSRFWhitelistForTest()
	t.Cleanup(utils.ResetSSRFWhitelistForTest)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "fail") {
			http.Error(w, "untrusted response", 500)
			return
		}
		_, _ = w.Write([]byte(`{"engines":[]}`))
	}))
	defer srv.Close()
	reader, err := docparser.NewHTTPDocumentReader("")
	require.NoError(t, err)
	defer reader.Close()
	audit := &docReaderAudit{}
	h := &SystemHandler{settings: docReaderSettings{}, documentReader: reader, auditSvc: audit}
	call := func(ctx context.Context, target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(`{"addr":"`+target+`"}`)).WithContext(ctx)
		h.ReconnectDocReader(c)
		return rec
	}
	user := types.WithPrincipalAuthSource(context.Background(), types.AuthSourceWeb)
	admin := context.WithValue(user, types.SystemAdminContextKey, true)
	key := types.APIKeyScope{ScopeType: types.APIKeyScopePlatform, KeyID: 7}
	require.Equal(t, 403, call(user, srv.URL).Code)
	require.Equal(t, 403, call(types.WithAPIKeyScope(admin, key), srv.URL).Code)
	require.Equal(t, 400, call(admin, "http://someone:secret@127.0.0.1").Code)
	require.Contains(t, call(admin, srv.URL+"/private-path").Body.String(), `"code":0`)
	require.Len(t, audit.entries, 1)
	require.NotContains(t, string(audit.entries[0].Details), "private-path")
	key.Capabilities = types.StringArray{string(types.APIKeyCapabilityManageVectorStores)}
	platform := types.WithAPIKeyScope(context.Background(), key)
	require.Contains(t, call(platform, srv.URL+"/switch").Body.String(), `"code":0`)
	require.Len(t, audit.entries, 2)
	require.Contains(t, string(audit.entries[1].Details), `"api_key_id":7`)
	failed := call(admin, srv.URL+"/fail")
	require.Contains(t, failed.Body.String(), `"code":1`)
	require.NotContains(t, failed.Body.String(), "untrusted response")
	require.Len(t, audit.entries, 2)
	addr, _, _ := h.getDocReaderConnInfo()
	require.Equal(t, srv.URL+"/switch", addr)
}
