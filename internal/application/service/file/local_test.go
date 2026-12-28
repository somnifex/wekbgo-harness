package file

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLocalGetFileURL_NoExternalURL verifies backward compatibility: without
// APP_EXTERNAL_URL, GetFileURL still returns the local:// path unchanged.
func TestLocalGetFileURL_NoExternalURL(t *testing.T) {
	svc := NewLocalFileService("/data/files", "")

	got, err := svc.GetFileURL(context.Background(), "local://1/abc/img.png")
	require.NoError(t, err)
	assert.Equal(t, "local://1/abc/img.png", got)
}

func TestLocalDeleteFileChecksProviderAndBackend(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	path := filepath.Join(root, "7", "kb", "source.pdf")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte("original"), 0600))
	local := NewLocalFileService(root, "")
	scoped := NewBackendScopedFileService("primary", local)
	for _, handle := range []string{
		"minio://7/kb/source.pdf",
		"storage://primary/minio://7/kb/source.pdf",
		"storage://other/local://7/kb/source.pdf",
	} {
		require.Error(t, scoped.DeleteFile(ctx, handle), handle)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, "original", string(data))
	}
	require.NoError(t, scoped.DeleteFile(ctx, "local://7/kb/source.pdf"))
	require.NoFileExists(t, path)
	require.NoError(t, os.WriteFile(path, []byte("second"), 0600))
	require.NoError(t, scoped.DeleteFile(ctx, "storage://primary/local://7/kb/source.pdf"))
	require.NoFileExists(t, path)
}

func TestLocalDeleteFileIsIdempotent(t *testing.T) {
	svc := NewLocalFileService(t.TempDir(), "")
	path, err := svc.SaveBytes(context.Background(), []byte("file"), "source.pdf", false)
	require.NoError(t, err)
	require.NoError(t, svc.DeleteFile(context.Background(), path))
	require.NoError(t, svc.DeleteFile(context.Background(), path))
	require.NoError(t, svc.DeleteFile(context.Background(), "local://7/kb/already-deleted.pdf"))
}

// TestNormalizePathForBase_StripsStorageBackendScope verifies that paths
// carrying the storage://<backend-id>/ scope wrapper (written by
// backend-scoped chains, e.g. "storage://uuid/local://10000/doc/file.md")
// resolve to the same file as their unscoped provider path. Scoped paths
// reach the raw provider on chains without the scoped wrapper — notably KB
// deletion — and previously fell into the relative-path branch, producing a
// nonexistent path under baseDir and silently leaking physical files.
func TestNormalizePathForBase_StripsStorageBackendScope(t *testing.T) {
	svc := NewLocalFileService("/data/files", "").(*localFileService)

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			"scoped provider path",
			"storage://3ac51020-0fe9-4eb6-a58e-e3f8eaee9d04/local://10000/doc1/file.md",
			"/data/files/10000/doc1/file.md",
		},
		{
			"scoped path after filepath.Clean collapsed double slashes",
			"storage:/3ac51020-0fe9-4eb6-a58e-e3f8eaee9d04/local:/10000/doc1/file.md",
			"/data/files/10000/doc1/file.md",
		},
		{
			"plain provider path unaffected",
			"local://10000/doc1/file.md",
			"/data/files/10000/doc1/file.md",
		},
		{
			"plain relative path unaffected",
			"10000/doc1/file.md",
			"/data/files/10000/doc1/file.md",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, filepath.ToSlash(svc.normalizePathForBase(tc.in)))
		})
	}
}
