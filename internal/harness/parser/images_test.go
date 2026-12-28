package parser

import (
	"bytes"
	"github.com/somnifex/wekbgo/internal/types"
	"image"
	"image/png"
	"strings"
	"testing"
)

func TestOriginalImageReferences(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	text := "![](nested/img.png)\n"
	offset := len([]rune(text))
	r := types.ReadResult{MarkdownContent: text + "25 MPa", SourceBlocks: []types.SourceBlock{{Start: 0, End: offset, Locator: types.SourceLocator{Page: 1}}, {Start: offset, End: offset + 6, Locator: types.SourceLocator{Page: 2}}}}
	pages, err := splitPages(&r)
	if err != nil {
		t.Fatal(err)
	}
	ref := types.ImageRef{OriginalRef: "nested/img.png", ImageData: b.Bytes()}
	if err := bindImages(pages, []types.ImageRef{ref}, "book"); err != nil {
		t.Fatal(err)
	}
	a, err := (Artifact{Pages: pages}).Finalize(t.Context())
	if err != nil || len(pages[0].Attachments) != 1 || !strings.Contains(a.Text, "wekbgo://document/book/image/") || string([]rune(a.Text)[a.Pages[1].Start:]) != "25 MPa" {
		t.Fatal(err, pages)
	}
	ref.ImageData = []byte("no image")
	if bindImages(pages, []types.ImageRef{ref}, "book") == nil {
		t.Fatal("无效图像")
	}
}
