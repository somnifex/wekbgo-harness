package docparser

import (
	"context"
	"github.com/somnifex/wekbgo/internal/types"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 仅在显式指定本地目录时读取材料，不进行网络推理。
func TestCompatibleLocalReports(t *testing.T) {
	root := os.Getenv("MC_REPORTS")
	if root == "" {
		t.Skip("未指定样本目录")
	}
	want := map[string]int{"HSE07_": 2, "csb031_": 80, "中国_liansheng_": 41, "中国_maoming_": 50}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".pdf") {
			return nil
		}
		for prefix, count := range want {
			if !strings.HasPrefix(d.Name(), prefix) {
				continue
			}
			delete(want, prefix)
			t.Run(prefix, func(t *testing.T) {
				t.Parallel()
				data, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				n := 0
				white := 0
				err = mcPages(context.Background(), &types.ReadRequest{FileContent: data, FileType: "pdf"}, func(i int, im image.Image) error {
					n++
					b := im.Bounds()
					if i != n || max(b.Dx(), b.Dy()) != 2000 {
						t.Fatalf("page %d %v", i, b)
					}
					if mcWhite(im) {
						white++
					}
					return nil
				})
				if err != nil || n != count {
					t.Fatalf("pages=%d/%d error=%v", n, count, err)
				}
				t.Logf("pages=%d white=%d", n, white)
			})
		}
		return nil
	})
	if err != nil || len(want) != 0 {
		t.Fatal(err, want)
	}
}
