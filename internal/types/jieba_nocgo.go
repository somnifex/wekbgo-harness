//go:build !cgo || wekbgo_harness

package types

import "strings"

type jiebaStub struct{}

func (*jiebaStub) Cut(s string, _ bool) []string {
	return strings.Fields(s)
}

func (*jiebaStub) CutForSearch(s string, _ bool) []string {
	return strings.Fields(s)
}

// Jieba is a fallback for pure-Go builds and the standalone Harness worker,
// which indexes text with its own tokenizer and ships no server dictionary.
var Jieba = &jiebaStub{}
