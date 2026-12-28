package searchutil

import (
	"encoding/json"
	"github.com/somnifex/wekbgo/internal/types"
	"testing"
)

func TestImageEvidenceOrdering(t *testing.T) {
	m := map[string]string{"a": `[{"url":"b","ocr_text":"first"},{"original_url":"a"}]`, "b": `[{"url":"b","ocr_text":"late","caption":"cap"}]`, "c": "?"}
	for i := 0; i < 50; i++ {
		var v []types.ImageInfo
		if json.Unmarshal([]byte(MergeImageInfoJSON(m)), &v) != nil || len(v) != 2 || v[0].OriginalURL != "a" || v[1].OCRText != "first" || v[1].Caption != "cap" {
			t.Fatal(v)
		}
	}
}

func TestImageChildSort(t *testing.T) {
	for i := 0; i < 50; i++ {
		m, _ := collectChildEvidence([]string{"t"}, func(ids []string) ([]*types.Chunk, error) {
			return []*types.Chunk{imageChild("1", "t", types.ChunkTypeImageOCR, "z", true), imageChild("2", "t", types.ChunkTypeImageOCR, "a", true)}, nil
		})
		var v []types.ImageInfo
		if json.Unmarshal([]byte(m["t"]), &v) != nil || len(v) != 2 || v[0].URL != "a" || v[1].URL != "z" {
			t.Fatal(v)
		}
	}
}
