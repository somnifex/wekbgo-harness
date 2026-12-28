package harness

import (
	"encoding/json"
	"errors"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"testing"
)

func TestBrowseAndImportConsent(t *testing.T) {
	c := newCore(t)
	for _, p := range []string{"a.md", "b.md"} {
		call(t, c, "save", result{"path": p, "content": "测试"})
	}
	a := call(t, c, "list", result{"limit": 1})
	b := call(t, c, "list", result{"limit": 1, "cursor": a["cursor"]})
	if b["cursor"] != nil || b["items"].([]vault.Entry)[0].Path != "b.md" {
		t.Fatal(b)
	}
	info := call(t, c, "preflight", result{"path": "b.md"})
	call(t, c, "update", result{"path": "b.md", "content": "新内容", "mode": "replace", "expectedHash": info["revision"]})
	raw, _ := json.Marshal(result{"path": "b.md", "revision": info["revision"]})
	if _, e := c.Run(t.Context(), "kb_import", raw); !errors.Is(e, vault.ErrConflict) {
		t.Fatal(e)
	}
	raw, _ = json.Marshal(result{"cursor": a["cursor"]})
	if _, e := c.Run(t.Context(), "kb_list", raw); e == nil {
		t.Fatal("过期游标")
	}
	if call(t, c, "inspect", result{"probe": "embedding"})["dimension"] != 1024 {
		t.Fatal("维度不符")
	}
}
