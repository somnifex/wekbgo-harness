package types

import (
	"strings"
	"testing"
)

func TestResolveDrivers(t *testing.T) {
	n := 0
	for _, d := range []string{"postgres", "sqlite"} {
		for r, caps := range retrieverEngineMapping {
			v, e := ResolveDrivers(d, r)
			bad := (r == "postgres" || r == "sqlite") && r != d
			if bad != (e != nil) {
				t.Fatal(d, r, e)
			}
			if !bad {
				n++
				if len(v) != 1 || v[0] != r || (len(caps) == 1) != (r == "elasticsearch_v7") {
					t.Fatal(v, caps)
				}
			}
		}
	}
	if n != 18 {
		t.Fatal(n)
	}
	for _, tc := range [][3]string{{"", "", "postgres"}, {"sqlite", "", "sqlite"}, {"sqlite", " qdrant, sqlite,qdrant ", "qdrant,sqlite"}, {"sqlite", ", ", ""}, {"mysql", "qdrant", ""}, {"postgres", "elasticsearch_v7,elasticsearch_v8", ""}, {"postgres", "xxx", ""}} {
		v, e := ResolveDrivers(tc[0], tc[1])
		if (tc[2] == "") != (e != nil) || strings.Join(v, ",") != tc[2] {
			t.Fatal(tc, v, e)
		}
	}
}
