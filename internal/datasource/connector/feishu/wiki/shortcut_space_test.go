package wiki

import (
	"github.com/somnifex/wekbgo/internal/datasource/connector/feishu/core"
	"testing"
)

func TestShortcutSpaceIsolation(t *testing.T) {
	nodes := []core.WikiNode{}
	for _, s := range []string{"a", "b"} {
		nodes = append(nodes, core.WikiNode{SpaceID: s, NodeToken: "x", NodeType: "origin"}, core.WikiNode{SpaceID: s, NodeToken: "y", NodeType: "shortcut", OriginNodeID: "x", OriginSpaceID: s})
	}
	out := filterShortcutSubtrees(nodes, core.WikiNodeListFailure{Node: nodes[0]})
	if len(out) != 3 || out[1].SpaceID != "a" || out[1].NodeToken != "y" || out[2].NodeToken != "x" {
		t.Fatal(out)
	}
	u := filterShortcutSubtrees(nodes, core.WikiNodeListFailure{})
	if len(u) != 4 {
		t.Fatal(u)
	}
}
