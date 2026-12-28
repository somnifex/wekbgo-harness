package parser

import (
	"strings"
	"testing"
)

func TestDataLocations(t *testing.T) {
	text, e := readJSON([]byte(`{"a/b":[{"~x":98234567891234567899},[]]}`))
	if e != nil || !strings.Contains(text, "/a~1b/0/~0x") || !strings.Contains(text, "98234567891234567899") {
		t.Fatal(text, e)
	}
	for _, v := range []string{"{}{}", "[1,]", strings.Repeat("[", 70) + strings.Repeat("]", 70)} {
		if _, e = readJSON([]byte(v)); e == nil {
			t.Fatal(v)
		}
	}
	d, e := Parse(t.Context(), "费用.csv", []byte("标识,金额,备注\n001,0,\"a\nb\"\n"), Options{Mode: "local"})
	if e != nil || d.Pages[0].RowLines[1] != [2]int{2, 3} {
		t.Fatal(e)
	}
}
