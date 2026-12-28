package service

import (
	"context"
	"errors"
	"github.com/somnifex/wekbgo/internal/models/chat"
	"github.com/somnifex/wekbgo/internal/types"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestWikiSegmentsBounded(t *testing.T) {
	for n, want := range map[int]int{20: 1, 21: 2} {
		input := strings.Repeat("文", n)
		parts := splitWikiContentSegments(input, 20)
		if len(parts) != want || strings.Join(parts, "") != input {
			t.Fatalf("%d characters: %q", n, parts)
		}
	}
	text := strings.Repeat("第一段。", 8) + "![照片](wkimg:0001)" + strings.Repeat("终", 20)
	parts := splitWikiContentSegments(text, 20)
	if strings.Join(parts, "") != text {
		t.Fatal(parts)
	}
	for _, v := range parts {
		if utf8.RuneCountInString(v) > 20 || strings.Contains(v, "照片") && !strings.Contains(v, "wkimg:0001)") {
			t.Fatal(v)
		}
	}
	if splitWikiContentSegments("![a]("+strings.Repeat("x", 200)+")", 10) != nil {
		t.Fatal("oversize image")
	}
	table := "|A|B|\n|---|---|\n"
	rows := splitWikiContentSegments(table+strings.Repeat("|1|2|\n", 12), 34)
	if len(rows) < 2 {
		t.Fatal(rows)
	}
	for _, v := range rows {
		if !strings.HasPrefix(v, table) || len(v) > 34 {
			t.Fatal(v)
		}
	}
}

func TestWikiRestoredOverlap(t *testing.T) {
	middle := &types.Chunk{Content: "XBC", SourceContent: "BC", StartAt: 1, EndAt: 3, IsEnabled: true, ContentRevision: 1}
	chunks := []*types.Chunk{nil, {Content: "disabled"},
		{Content: "AB", EndAt: 2, IsEnabled: true}, middle,
		{Content: "CD", StartAt: 2, EndAt: 4, IsEnabled: true},
	}
	if got := reconstructContent(chunks); got != "AB\nXBC\nCD" {
		t.Fatalf("edited: %q", got)
	}
	middle.Content = middle.SourceContent
	middle.ContentRevision++
	if got := reconstructContent(chunks); got != "ABCD" {
		t.Fatalf("restored: %q", got)
	}
}

func TestWikiEditedTextAndBudgets(t *testing.T) {
	got := reconstructContent([]*types.Chunk{nil, {Content: "disabled"}, {IsEnabled: true, Content: "new", ContentRevision: 1}, {IsEnabled: true, Content: "tail", StartAt: 1}})
	if got != "new\ntail" {
		t.Fatal(got)
	}
	t.Setenv("WEKBGO_WIKI_INGEST_TIMEOUT", "2h")
	if WikiClaimStaleAfter() != 150*time.Minute {
		t.Fatal(WikiClaimStaleAfter())
	}
	t.Setenv("WEKBGO_WIKI_REWRITE_MAX_INPUT_BYTES", "5")
	if err := (*wikiRequest)(nil).before(t.Context(), "wiki_page_modify", []chat.Message{{Content: "甲"}, {Content: "ab"}}); err != nil {
		t.Fatal(err)
	}
	if err := (*wikiRequest)(nil).before(context.Background(), "wiki_page_modify", []chat.Message{{Content: "甲"}, {Content: "乙"}}); !errors.Is(err, errRewriteBudget) {
		t.Fatal(err)
	}
}
