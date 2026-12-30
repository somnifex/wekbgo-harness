package vault

import (
	"bytes"
	"fmt"
	"testing"
)

func BenchmarkUploadPublish(b *testing.B) {
	for _, size := range []int{1 << 20, 16 << 20} {
		b.Run(fmt.Sprintf("%dMiB", size>>20), func(b *testing.B) {
			store, err := Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			defer store.Close()
			if err := store.MkdirAll(".wekbgo", 0700); err != nil {
				b.Fatal(err)
			}
			data := bytes.Repeat([]byte{42}, size)
			digest := Hash(data)
			b.ReportAllocs()
			b.SetBytes(int64(size))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				upload, err := store.BeginUpload(fmt.Sprintf("sample-%d.pdf", i), int64(size))
				if err != nil {
					b.Fatal(err)
				}
				for offset := 0; offset < size; offset += 256 << 10 {
					if err := upload.Append(int64(offset), data[offset:min(offset+256<<10, size)]); err != nil {
						b.Fatal(err)
					}
				}
				if _, err := upload.Publish(b.Context(), digest, func(_ string, content []byte) error {
					if len(content) != size {
						b.Fatal("原件大小不符")
					}
					return nil
				}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
