package searchutil

import (
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestRepeatedCaptionPositions(t *testing.T) {
	for _, enrich := range []func(string, string) string{EnrichContentCaptionOnly, EnrichContentCaptionAndOCR} {
		got := enrich("![x](a.png)\n![x](a.png)", `[{"url":"a.png","caption":"A"},{"url":"b.png","caption":"B"}]`)
		require.Equal(t, 2, strings.Count(got, "![x](a.png)\n<image_caption>A</image_caption>"))
		require.Equal(t, 1, strings.Count(got, "<image_caption>B</image_caption>"))
	}
}
