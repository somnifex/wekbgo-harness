package sourceloc

import (
	"github.com/somnifex/wekbgo/internal/types"
	"strings"
	"testing"
)

func TestCompatibleExactRow(t *testing.T) {
	old := "![](x)\n| 一 | 2 |\n| 二 | 2 |"
	target := strings.Replace(old, "(x)", "(local://test/a.png)", 1)
	n := runeCount(old) - 3
	blocks := []types.SourceBlock{{Start: n, End: n + 1, Locator: types.SourceLocator{SourceID: "mineru_compatible:p2-b1:r2-c2", Page: 2}}}
	out := RemapBlocks(blocks, old, target)
	if len(out) != 1 || out[0].Start != runeCount(target)-3 || out[0].Locator.Page != 2 {
		t.Fatal(out)
	}
	for _, bad := range []string{strings.Replace(target, "二", "三", 1), target + "\n| 二 | 2 |"} {
		if len(RemapBlocks(blocks, old, bad)) != 0 {
			t.Fatal("修改或歧义行保留了定位")
		}
	}
}
