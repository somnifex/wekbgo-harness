package parser

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"testing"
)

func TestCloudBoundary(t *testing.T) {
	rows := []string{"编号", "描述"}
	layout := TableLayout{Box: []float64{.1, .1, .9, .9}, Columns: []float64{.1, .5}, Title: "日报"}
	native := []Page{}
	for i, id := range []string{"1", "2", "3", "1"} {
		native = append(native, Page{Number: i + 1, Tables: [][][]string{{rows, {id, "阀门"}}}, Layouts: []TableLayout{layout}})
	}
	var parts []Page
	for _, i := range []int{2, 3, 0, 1} {
		parts = append(parts, Page{Number: i + 1, Text: "| 编号 | 描述 |\n| --- | --- |\n| " + native[i].Tables[0][1][0] + " | 阀门 |"})
	}
	got, err := alignPages(native, parts)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := (Artifact{Pages: got}).Finalize(t.Context())
	if err != nil || doc.Pages[3].Continuation != nil {
		t.Fatal(doc, err)
	}
	for _, i := range []int{1, 2} {
		link := doc.Pages[i].Continuation
		if link == nil || link.PreviousPage != i || doc.Pages[i].Number != i+1 {
			t.Fatal(i, link)
		}
	}
	for _, bad := range [][]Page{parts[:3], append(parts, parts[0]), {{Number: 5}}, {{Number: 0}}} {
		if _, err := alignPages(native, bad); err == nil {
			t.Fatal(bad)
		}
	}
	native[1] = Page{Number: 2, Blank: true}
	if got, err := alignPages(native, parts[:3]); err != nil || !got[1].Blank {
		t.Fatal(got, err)
	}
}

func TestCloudSplit(t *testing.T) {
	py := os.Getenv("WEKBGO_PYTHON")
	if py == "" {
		py = "python"
	}
	src, err := exec.CommandContext(t.Context(), py, "-I", "-B", "-c", "import sys,pymupdf;d=pymupdf.open();[d.new_page().insert_text((60,60),str(i)) for i in range(205)];sys.stdout.buffer.write(d.tobytes())").Output()
	if err != nil {
		t.Skip("需要 PyMuPDF")
	}
	pages, parts, err := cloudParts(t.Context(), src)
	if err != nil || pages != 205 || len(parts) != 3 {
		t.Fatal(pages, len(parts), err)
	}
	for _, start := range []int{1, 101, 201} {
		cmd := exec.CommandContext(t.Context(), py, "-I", "-B", "-c", "import sys,pymupdf;d=pymupdf.open(stream=sys.stdin.buffer.read(),filetype='pdf');print(len(d),int(d[0].get_text())+1)")
		cmd.Stdin = bytes.NewReader(parts[start])
		v, e := cmd.Output()
		if e != nil || string(bytes.TrimSpace(v)) != map[int]string{1: "100 1", 101: "100 101", 201: "5 201"}[start] {
			t.Fatal(start, e, string(v))
		}
	}
}
func TestPartSequence(t *testing.T) {
	for _, span := range [][]uint32{{1, 2}, {2, 1}, {1, 1}, {1, 3}, {1, 1, 1, 1}, {1, 1, 3, 3}} {
		var b bytes.Buffer
		binary.Write(&b, binary.BigEndian, uint32(2))
		for i := 0; i < len(span); i += 2 {
			binary.Write(&b, binary.BigEndian, []uint32{span[i], span[i+1], 5})
			b.WriteString("%PDF-")
		}
		_, _, e := decodeParts(b.Bytes())
		if (span[0] == 1 && span[1] == 2) != (e == nil) {
			t.Fatal(span, e)
		}
	}
}
