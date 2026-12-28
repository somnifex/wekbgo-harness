package kbtools

import (
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"regexp"
	"testing"
)

func TestDocumentFAQ(t *testing.T) {
	c := &types.Chunk{ChunkType: types.ChunkTypeFAQ, Content: "问题"}
	require.NoError(t, c.SetFAQMetadata(&types.FAQChunkMetadata{StandardQuestion: "问题", Answers: []string{"答案甲", "答案乙"}}))
	for _, v := range []struct {
		patterns []string
		want     bool
	}{{[]string{"答案甲"}, true}, {[]string{"问题", "答案乙"}, true}, {[]string{"甲.*答案乙"}, false}, {[]string{"缺失"}, false}} {
		var ms []*regexp.Regexp
		for _, p := range v.patterns {
			ms = append(ms, regexp.MustCompile(p))
		}
		require.Equal(t, v.want, matchesDocumentQuery(c, c.Content, ms))
	}
	c.ChunkType = types.ChunkTypeText
	require.False(t, matchesDocumentQuery(c, c.Content, []*regexp.Regexp{regexp.MustCompile("答案")}))
}
