package search

import (
	"context"
	"errors"
)

// Probe checks document and query embeddings without modifying the active index.
func (x *Index) Probe(ctx context.Context) (map[string]any, error) {
	dim := 0
	for _, text := range []string{"资料样张：水在标准气压下的沸点为 100 摄氏度。", "水的沸点是多少？"} {
		v, err := x.m.embedQuery(ctx, []string{text})
		if err != nil {
			return nil, err
		}
		if len(v) != 1 {
			return nil, errors.New("模型检测结果数量异常")
		}
		if _, err = encode(v[0], dim); err != nil {
			return nil, err
		}
		dim = len(v[0])
	}
	return map[string]any{"dimension": dim, "provider": x.m.provider, "model": x.m.name}, nil
}
