package harness

import (
	"context"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/types"
	"testing"
)

func TestLayoutChoice(t *testing.T) {
	o := parser.Options{Endpoint: "https://example.invalid", Model: "A", LayoutMode: "auto"}
	c := Core{probes: map[string]any{featureKey(o, "layout"): false, featureKey(o, "text"): true}}
	if err := c.resolveLayout(&o); err != nil || o.LayoutMode != "page" {
		t.Fatal(err, o.LayoutMode)
	}
	o.LayoutMode = "native"
	if c.resolveLayout(&o) == nil {
		t.Fatal("显式原生版面不可静默回退")
	}
	o.Key = "rotated"
	if err := c.resolveLayout(&o); err != nil || o.LayoutMode != "native" {
		t.Fatal("不应复用其他凭据的检测结果")
	}
}

func TestProbeIsIndependent(t *testing.T) {
	c := newCore(t)
	o := parser.Options{Endpoint: "https://example.invalid", Model: "A"}
	calls := 0
	test := func(ctx context.Context, cfg *types.ParserEngineConfig, name string) (bool, error) {
		calls++
		if name == "layout" {
			return false, context.DeadlineExceeded
		}
		return name == "text", nil
	}
	for _, n := range []int{2, 3, 5} {
		if n == 5 {
			o.Model = "B"
		}
		out, err := c.probeFeatures(t.Context(), "basic", o, test)
		if err != nil || calls != n {
			t.Fatal(err, calls)
		}
		caps := out.(result)["capabilities"].(result)
		if len(caps) != 2 || caps["text"] != true || caps["layout"] != nil {
			t.Fatal(caps)
		}
	}
	out, err := c.probeFeatures(t.Context(), "full", o, test)
	if err != nil || out.(result)["calls"] != 4 {
		t.Fatal(out, err)
	}
	stop, cancel := context.WithCancel(t.Context())
	cancel()
	previous := calls
	if _, err := c.probeFeatures(stop, "basic", o, test); err == nil || calls != previous {
		t.Fatal("取消后仍发出请求")
	}
}
