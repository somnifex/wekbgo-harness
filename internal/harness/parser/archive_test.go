package parser

import (
	"archive/zip"
	"bytes"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func containerFixture(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, data := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestArchiveReaders(t *testing.T) {
	if _, err := exec.LookPath("python"); err != nil {
		t.Skip("需要 Python 3")
	}
	opts := Options{Mode: "local"}
	files := map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="O/package.opf"/></rootfiles></container>`,
		"O/package.opf":          `<package><manifest><item id="a" href="a.xhtml"/><item id="b" href="b.xhtml"/></manifest><spine><itemref idref="b"/><itemref idref="a"/></spine></package>`,
		"O/a.xhtml":              "<h1>同名</h1>后文", "O/b.xhtml": `<h1>同名</h1>前文<img src="../img.png"/>`, "img.png": "fixture",
	}
	a, err := Parse(t.Context(), "书.epub", containerFixture(t, files), opts)
	if err != nil || len(a.Pages) != 2 || a.Pages[0].Sheet != "O/b.xhtml" || a.Pages[1].Number != 2 || !slices.Equal(a.Pages[0].Attachments, []string{"img.png"}) {
		t.Fatal(err, a.Pages)
	}
	delete(files, "O/b.xhtml")
	if _, err = Parse(t.Context(), "书.epub", containerFixture(t, files), opts); err == nil || !strings.Contains(err.Error(), "章节") {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"content.json": `[{"rootTopic":{"id":"root","children":{"attached":[{"id":"a","title":"同名"},{"id":"b","title":"同名"}]}}}]`,
		"content.xml":  `<xmap-content xmlns="urn:xmind"><sheet><topic id="root"><children><topics><topic id="a"><title>同名</title></topic><topic id="b"><title>同名</title></topic></topics></children></topic></sheet></xmap-content>`,
	} {
		a, err = Parse(t.Context(), "树.xmind", containerFixture(t, map[string]string{name: data}), opts)
		if err != nil || len(a.Pages) != 1 || len(a.Pages[0].Topics) != 3 || !slices.Equal(a.Pages[0].Topics[2], []string{"root", "b"}) || !slices.Equal(a.Pages[0].Topics[1], []string{"root", "a"}) {
			t.Fatal(name, err, a.Pages)
		}
	}
	body := `MIME-Version: 1.0
Content-Type: multipart/related; boundary=parts

--parts
Content-Type: text/html; charset=utf-8

<h1>标题</h1><nav>忽略</nav><script>忽略</script><img src="cid:fig"><img src="https://example.invalid/p.png"><table><tr><td>正文</td></tr></table>
--parts
Content-Type: image/png
Content-ID: <fig>
Content-Transfer-Encoding: base64

aW1n
--parts--
`
	a, err = Parse(t.Context(), "页.mhtml", []byte(body), opts)
	if err != nil || len(a.Pages) != 1 || !slices.Equal(a.Pages[0].Attachments, []string{"part-2"}) || len(a.Pages[0].Tables) != 1 || strings.Contains(a.Text, "忽略") || !strings.Contains(a.Text, "图片缺失") || !strings.Contains(a.Text, "正文") {
		t.Fatal(err, a.Pages)
	}
}
