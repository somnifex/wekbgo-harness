package harness

import (
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"testing"
)

func TestSelectedSuggestions(t *testing.T) {
	c := newCore(t)
	for path, text := range map[string]string{"A.md": "相同", "B.md": "相同", "链接.md": "[[旧库/目标]]", "目标.md": "文件", "主题甲.md": "---\ntags: [检修]\n---\n甲", "主题乙.md": "---\ntags: [检修]\n---\n乙"} {
		if _, e := c.store.Save(path, []byte(text), ""); e != nil {
			t.Fatal(e)
		}
	}
	list := call(t, c, "suggest", result{})["items"].([]vault.Suggestion)
	if len(list) != 3 {
		t.Fatal(list)
	}
	var selected []string
	for _, item := range list {
		if item.Kind == "重复笔记" {
			continue
		}
		if item.Kind == "关联主题" {
			if _, e := c.store.Save(item.Path, []byte("手工编辑"), item.Revision); e != nil {
				t.Fatal(e)
			}
		}
		selected = append(selected, item.ID)
	}
	for attempt := 0; attempt < 2; attempt++ {
		rows := call(t, c, "suggest", result{"confirm": true, "selections": selected})["updates"].([]result)
		applied := 0
		for _, r := range rows {
			if r["applied"] == true {
				applied++
			}
		}
		if applied != 1-attempt {
			t.Fatal(rows)
		}
	}
	for path, text := range map[string]string{"A.md": "相同", "B.md": "相同", "链接.md": "[[目标.md]]"} {
		if b, err := c.store.Note(path); err != nil || string(b) != text {
			t.Fatal(path, string(b), err)
		}
	}
}
