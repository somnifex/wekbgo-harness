package parser

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/somnifex/wekbgo/internal/types"
)

var imageReference = regexp.MustCompile(`\]\([^)\n]+\)|src="[^"\n]+"|src='[^'\n]+'`)

// 先按原始码点切页，再改写图片引用，避免长地址改变后续正文的所属页。
func bindImages(pages []Page, refs []types.ImageRef, digest string) error {
	if len(refs) == 0 {
		return nil
	}
	byName := make(map[string]string, len(refs))
	for _, ref := range refs {
		if ref.IsOriginal {
			continue
		}
		name, err := url.PathUnescape(strings.TrimPrefix(ref.OriginalRef, "./"))
		if err != nil || !fs.ValidPath(name) || strings.ContainsAny(name, ":\\") {
			return ErrFormat
		}
		switch http.DetectContentType(ref.ImageData) {
		case "image/jpeg", "image/png", "image/gif", "image/webp", "image/bmp":
		default:
			return ErrFormat
		}
		id := fmt.Sprintf("wekbgo://document/%s/image/%x", digest, sha256.Sum256(ref.ImageData))
		if prev, exists := byName[ref.OriginalRef]; exists && prev != id {
			return ErrFormat
		}
		byName[ref.OriginalRef] = id
	}
	for i := range pages {
		p := &pages[i]
		seen := map[string]bool{}
		replace := func(match string) string {
			start := 2
			if strings.HasPrefix(match, "src=") {
				start = 5
			}
			id, ok := byName[match[start:len(match)-1]]
			if !ok {
				return match
			}
			if !seen[id] {
				p.Attachments = append(p.Attachments, id)
				seen[id] = true
			}
			return match[:start] + id + match[len(match)-1:]
		}
		p.Text = imageReference.ReplaceAllStringFunc(p.Text, replace)
		for j := range p.Regions {
			p.Regions[j].Text = imageReference.ReplaceAllStringFunc(p.Regions[j].Text, replace)
		}
	}
	return nil
}
