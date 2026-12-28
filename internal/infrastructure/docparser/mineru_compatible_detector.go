package docparser

import (
	"context"
	"image"
)

type layoutKey struct{}

// LayoutDetector returns normalized MinerU blocks in reading order for one page.
type LayoutDetector func(context.Context, int, image.Image) (string, error)

func WithLayoutDetector(ctx context.Context, detector LayoutDetector) context.Context {
	return context.WithValue(ctx, layoutKey{}, detector)
}
func (c *mcReader) detectLayout(ctx context.Context, im image.Image) ([]mcBlock, error) {
	var raw string
	var e error
	if detector, ok := ctx.Value(layoutKey{}).(LayoutDetector); ok {
		raw, e = detector(ctx, c.page, im)
	} else {
		raw, e = c.predict(ctx, mcResize(im, 1036, 1036), mcDetect)
	}
	if e != nil {
		return nil, e
	}
	return mcLayout(raw)
}
