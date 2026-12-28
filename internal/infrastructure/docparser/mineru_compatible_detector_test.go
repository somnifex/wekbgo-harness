package docparser

import (
	"context"
	"image"
	"testing"
)

func TestCompatibleFeatureSamples(t *testing.T) {
	for _, c := range []struct {
		name, prompt, value string
		ok                  bool
	}{
		{"layout", mcDetect, "10 10 900 900text", true}, {"text", mcText, "Document 6729", true}, {"formula", "\nFormula Recognition:", "x + 23 = 49", true}, {"image", "\nImage Analysis:", "FIG 8723", true}, {"table", "\nTable Recognition:", "<fcel>A<fcel>B<fcel>C<nl><fcel>17<ecel><fcel>89<nl>", true}, {"table", "\nTable Recognition:", "17 89", false},
	} {
		r := mcMock(t, []mcStep{{c.prompt, c.value, 1036, 1036}})
		ok, e := r.feature(t.Context(), c.name)
		if e != nil || ok != c.ok {
			t.Fatal(c.name, e, ok)
		}
	}
	ctx := WithLayoutDetector(t.Context(), func(context.Context, int, image.Image) (string, error) { return "0 0 1000 1000text", nil })
	blocks, err := mcMock(t, nil).detectLayout(ctx, image.NewRGBA(image.Rect(0, 0, 100, 100)))
	if err != nil || len(blocks) != 1 {
		t.Fatal(err)
	}
}
