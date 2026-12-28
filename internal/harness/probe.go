package harness

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/types"
)

func featureKey(o parser.Options, feature string) string {
	return fmt.Sprintf("%s\x00%s\x00%x/v1/%s", o.Endpoint, o.Model, sha256.Sum256([]byte(o.Key)), feature)
}

// 仅依据用户主动检测过的能力选择路径，不在导入时额外探测或切换服务。
func (c *Core) resolveLayout(o *parser.Options) error {
	if o.LayoutMode != "auto" && o.LayoutMode != "native" {
		return nil
	}
	if c.probes[featureKey(*o, "layout")] != false {
		return nil
	}
	if o.LayoutMode == "native" || c.probes[featureKey(*o, "text")] != true {
		return errors.New("版面检测未通过，请选择其他版面分析方式")
	}
	o.LayoutMode = "page"
	return nil
}

func (c *Core) probe(ctx context.Context, mode string) (any, error) {
	o := parser.FromEnv()
	if o.Mode != "mineru" || o.MinerUMode != "compatible" || !o.AllowRemote {
		return nil, errors.New("请先启用并授权 MinerU 兼容接口")
	}
	return c.probeFeatures(ctx, mode, o, docparser.ProbeMinerUFeature)
}

func (c *Core) probeFeatures(ctx context.Context, mode string, o parser.Options, predict func(context.Context, *types.ParserEngineConfig, string) (bool, error)) (any, error) {
	tests := map[string][]string{"basic": {"layout", "text"}, "full": {"layout", "text", "table", "formula", "image"}, "table": {"table"}, "formula": {"formula"}, "image": {"image"}}[mode]
	if len(tests) == 0 || len(tests) > o.MaxRequests {
		return nil, errors.New("检测项目无效或次数超出限制")
	}
	cfg := &types.ParserEngineConfig{MinerUCompatibleBaseURL: o.Endpoint, MinerUCompatibleModel: o.Model, MinerUCompatibleAPIKey: o.Key}
	if c.probes == nil {
		c.probes = map[string]any{}
	}
	capabilities := result{}
	calls := 0
	for _, test := range tests {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		key := featureKey(o, test)
		if ok := c.probes[key]; ok != nil {
			capabilities[test] = ok
			continue
		}
		ok, err := predict(ctx, cfg, test)
		calls++
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			// 版面检测不可用的服务仍可能支持文字识别，暂时失败不写入能力缓存。
			capabilities[test] = nil
			continue
		}
		capabilities[test] = ok
		c.probes[key] = ok
	}
	return result{"model": o.Model, "capabilities": capabilities, "calls": calls}, nil
}
