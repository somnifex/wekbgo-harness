package docparser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/utils"
)

func TestMinerUServiceTransport(t *testing.T) {
	t.Setenv("SSRF_WHITELIST", "127.0.0.1")
	utils.ResetSSRFWhitelistForTest()
	t.Cleanup(utils.ResetSSRFWhitelistForTest)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"Document 6729"}}]}`)
	})
	plain, secure := httptest.NewServer(handler), httptest.NewTLSServer(handler)
	defer plain.Close()
	defer secure.Close()
	for _, tc := range []struct {
		url, skip string
		ok        bool
	}{{plain.URL, "false", true}, {secure.URL, "true", true}, {secure.URL, "false", false}} {
		t.Setenv("WEKBGO_MINERU_INSECURE_TLS", tc.skip)
		cfg := &types.ParserEngineConfig{MinerUCompatibleBaseURL: tc.url, MinerUCompatibleModel: "local", MinerUCompatibleAPIKey: "test"}
		ok, err := ProbeMinerUFeature(context.Background(), cfg, "text")
		if ok != tc.ok || (err == nil) != tc.ok {
			t.Fatalf("%s skip=%s: %v %v", tc.url, tc.skip, ok, err)
		}
	}
	t.Setenv("WEKBGO_MINERU_INSECURE_TLS", "true")
	v1 := newMinerUV1Client(secure.URL, "", time.Second, true)
	for _, client := range []*http.Client{v1.apiClient, v1.bulkClient} {
		resp, err := client.Get(secure.URL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if resp, err := minerUHTTPClient(utils.SSRFSafeHTTPClientConfig{}).Get(secure.URL); err == nil {
		resp.Body.Close()
		t.Fatal("云服务错误地接受了自签证书")
	}
}
