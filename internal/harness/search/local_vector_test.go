package search

import "testing"

func TestLocalVectorCancellation(t *testing.T) {
	// 这两个数字的局部特征落入同一槽位且符号相反。
	if _, err := encode(localVector("100 36"), 1024); err != nil {
		t.Fatal(err)
	}
	if _, err := encode(make([]float32, 1024), 1024); err == nil {
		t.Fatal("意外接受了空向量")
	}
}
