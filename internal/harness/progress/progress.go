// Package progress reports work without sending file names or model inputs.
package progress

import "context"

type key struct{}
type Event struct {
	Stage   string `json:"stage"`
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Calls   int    `json:"calls,omitempty"`
	ScanMs  int64  `json:"scanMs,omitempty"`
	WriteMs int64  `json:"writeMs,omitempty"`
	Cached  int    `json:"cached,omitempty"`
}

func With(ctx context.Context, send func(Event)) context.Context {
	return context.WithValue(ctx, key{}, send)
}
func Report(ctx context.Context, event Event) {
	if send, ok := ctx.Value(key{}).(func(Event)); ok && ctx.Err() == nil {
		send(event)
	}
}
