package client

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAuthConfigForAddress(t *testing.T) {
	const bundled = "docreader:50051"
	path := filepath.Join(t.TempDir(), "token")
	t.Setenv("DOCREADER_ADDR", bundled)
	t.Setenv("GRPC_AUTH_TOKEN", "")
	t.Setenv("DOCREADER_BUNDLED_TOKEN_FILE", path)
	if _, err := LoadAuthConfigForAddress(bundled); err == nil {
		t.Fatal("missing token accepted")
	}
	for _, value := range []string{" ", "local"} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadAuthConfigForAddress(bundled)
		if value == " " && err == nil || value == "local" && (err != nil || cfg.AuthToken != value) {
			t.Fatalf("unexpected token result: %v", err)
		}
	}
	t.Setenv("GRPC_AUTH_TOKEN", "explicit")
	for addr, want := range map[string]string{bundled: "explicit", "docreader:50052": "", "other:50051": ""} {
		cfg, err := LoadAuthConfigForAddress(addr)
		if err != nil || cfg.AuthToken != want {
			t.Errorf("unexpected credentials at %s", addr)
		}
	}
}
