package search

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRerankKeepsFirstKeywordEvidence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"results":[{"index":2,"relevance_score":0.9},{"index":1,"relevance_score":0.8},{"index":0,"relevance_score":0.1}]}`)
	}))
	defer server.Close()
	for _, test := range []struct {
		keyword int
		want    string
	}{{-1, "CBA"}, {0, "CAB"}, {1, "CBA"}, {2, "CBA"}} {
		hits := []Hit{{Snippet: "A"}, {Snippet: "B"}, {Snippet: "C"}}
		if test.keyword >= 0 {
			hits[test.keyword].Channels = []string{"keyword"}
		}
		got, err := (model{rankURL: server.URL}).rerank(context.Background(), "HSE", hits)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 3 || got[0].Snippet+got[1].Snippet+got[2].Snippet != test.want {
			t.Errorf("keyword=%d: got %+v, want %s", test.keyword, got, test.want)
		}
	}
}
