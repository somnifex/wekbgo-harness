package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/somnifex/wekbgo/internal/utils"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Set WEKBGO_TEST_MINIO_{ENDPOINT,PEER,ACCESS,SECRET,NEXT_ACCESS,NEXT_SECRET}
// for two disposable loopback servers. Both must accept the first test account
// and the first server must also accept the second account for the same bucket.
func TestMinIOStorageIntegration(t *testing.T) {
	endpoint := os.Getenv("WEKBGO_TEST_MINIO_ENDPOINT")
	if endpoint == "" {
		t.Skip("requires two disposable MinIO servers")
	}
	setting := func(name string) string {
		t.Helper()
		value := os.Getenv("WEKBGO_TEST_MINIO_" + name)
		require.NotEmpty(t, value, name)
		return value
	}
	peer := setting("PEER")
	require.NotEqual(t, endpoint, peer)
	for _, address := range []string{endpoint, peer} {
		host, _, err := net.SplitHostPort(address)
		require.NoError(t, err)
		require.Equal(t, "127.0.0.1", host)
	}
	access, secret := setting("ACCESS"), setting("SECRET")
	nextAccess, nextSecret := setting("NEXT_ACCESS"), setting("NEXT_SECRET")
	require.True(t, nextAccess != access && nextSecret != secret)
	t.Setenv("STORAGE_ALLOW_LIST", "minio")
	t.Setenv("SYSTEM_AES_KEY", rand.Text()[:16]+rand.Text()[:16])
	utils.SetSSRFWhitelistFromRaw("127.0.0.1")
	t.Cleanup(utils.ResetSSRFWhitelistForTest)
	ctx, cancel := context.WithTimeout(webUserCtx("admin", true), time.Minute)
	defer cancel()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&types.StorageBackend{}))
	repo := repository.NewStorageBackendRepository(db)
	service := NewStorageBackendService(repo, db)
	bucket := "wekbgo-" + uuid.NewString()
	create := func(address, name string) (*types.StorageBackend, *minio.Client) {
		t.Helper()
		client, err := minio.New(address, &minio.Options{Creds: credentials.NewStaticV4(access, secret, "")})
		require.NoError(t, err)
		require.NoError(t, client.MakeBucket(ctx, name, minio.MakeBucketOptions{}))
		t.Cleanup(func() {
			cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
			defer done()
			for object := range client.ListObjects(cleanup, name, minio.ListObjectsOptions{Recursive: true}) {
				require.NoError(t, object.Err)
				require.NoError(t, client.RemoveObject(cleanup, name, object.Key, minio.RemoveObjectOptions{}))
			}
			require.NoError(t, client.RemoveBucket(cleanup, name))
		})
		backend := &types.StorageBackend{Name: uuid.NewString(), Provider: "minio", Config: types.StorageBackendConfig{
			Endpoint: address, BucketName: name, AccessKeyID: access, SecretAccessKey: secret,
		}}
		require.NoError(t, service.Create(ctx, backend))
		return backend, client
	}
	resolve := func(id string) interfaces.FileService {
		t.Helper()
		svc, provider, err := service.ResolveFileService(ctx, id, "minio", "")
		require.NoError(t, err)
		require.Equal(t, "minio", provider)
		return svc
	}
	first, client := create(endpoint, bucket)
	second, otherClient := create(peer, bucket)
	third, _ := create(endpoint, "other-"+bucket)
	a, b := resolve(first.ID), resolve(second.ID)
	const payload = "primary document"
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", "sample.txt")
	require.NoError(t, err)
	_, err = io.WriteString(part, payload)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	form, err := multipart.NewReader(&body, w.Boundary()).ReadForm(1024)
	require.NoError(t, err)
	defer form.RemoveAll()
	source, err := a.SaveFile(ctx, form.File["file"][0], "doc")
	require.NoError(t, err)
	id, inner, ok := types.ParseStorageBackendPath(source)
	require.True(t, ok)
	require.Equal(t, first.ID, id)
	prefix := "minio://" + bucket + "/"
	require.True(t, strings.HasPrefix(inner, prefix+"objects/doc/"))
	put := func(client *minio.Client, name, key, value string) {
		t.Helper()
		_, err := client.PutObject(ctx, name, key, strings.NewReader(value), int64(len(value)), minio.PutObjectOptions{})
		require.NoError(t, err)
	}
	key := strings.TrimPrefix(inner, prefix)
	put(otherClient, bucket, key, "peer document")
	put(client, third.Config.BucketName, key, "another bucket")
	foreignBucket := "minio://" + third.Config.BucketName + "/" + key
	peerSource := types.BuildStorageBackendPath(second.ID, inner)
	read := func(svc interfaces.FileService, path, want string) {
		t.Helper()
		r, err := svc.GetFile(ctx, path)
		require.NoError(t, err)
		defer r.Close()
		data, err := io.ReadAll(r)
		require.NoError(t, err)
		require.Equal(t, want, string(data))
	}
	signedRead := func(svc interfaces.FileService, path, want string) {
		t.Helper()
		signed, err := svc.GetFileURL(ctx, path)
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, signed, nil)
		require.NoError(t, err)
		require.NotEmpty(t, req.URL.Query().Get("X-Amz-Signature"))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal("GET of presigned object failed")
		}
		defer res.Body.Close()
		require.Equal(t, http.StatusOK, res.StatusCode)
		data, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.Equal(t, want, string(data))
	}
	read(a, source, payload)
	signedRead(a, source, payload)
	signedRead(b, peerSource, "peer document")
	put(client, bucket, "10001/doc/legacy.txt", "legacy")
	signedRead(a, prefix+"10001/doc/legacy.txt", "legacy")
	for _, bad := range []string{peerSource, foreignBucket, types.BuildStorageBackendPath(first.ID, source), prefix + "a//b", prefix + "a?b"} {
		_, err := a.GetFileURL(ctx, bad)
		require.Error(t, err)
		_, err = a.GetFile(ctx, bad)
		require.Error(t, err)
		_, err = a.CopyFile(ctx, bad, "copy")
		require.Error(t, err)
		require.Error(t, a.DeleteFile(ctx, bad))
	}
	copyPath, err := a.CopyFile(ctx, source, "copy")
	require.NoError(t, err)
	require.NotEqual(t, source, copyPath)
	require.NoError(t, a.DeleteFile(ctx, source))
	_, err = client.StatObject(ctx, bucket, strings.TrimPrefix(inner, prefix), minio.StatObjectOptions{})
	require.Equal(t, "NoSuchKey", minio.ToErrorResponse(err).Code)
	read(a, copyPath, payload)
	read(b, peerSource, "peer document")
	read(resolve(third.ID), foreignBucket, "another bucket")

	// Read persisted values through both the model and raw SQL. Neither
	// assertion errors nor the silent test logger should print credentials.
	check := func(name, user, password string) types.StorageBackend {
		t.Helper()
		row, err := repo.GetByID(ctx, first.ID)
		require.NoError(t, err)
		require.Equal(t, name, row.Name)
		require.True(t, row.Config.AccessKeyID == user && row.Config.SecretAccessKey == password)
		var raw []byte
		require.NoError(t, conn.QueryRowContext(ctx, "SELECT config FROM storage_backends WHERE id = ?", first.ID).Scan(&raw))
		var stored types.StorageBackendConfig
		require.NoError(t, json.Unmarshal(raw, &stored))
		require.True(t, strings.HasPrefix(stored.AccessKeyID, utils.EncPrefix) && strings.HasPrefix(stored.SecretAccessKey, utils.EncPrefix))
		for _, value := range []string{access, secret, nextAccess, nextSecret} {
			require.False(t, bytes.Contains(raw, []byte(value)))
		}
		masked := types.NewStorageBackendResponse(row)
		require.True(t, masked.Config.AccessKeyID == types.RedactedSecretPlaceholder && masked.Config.SecretAccessKey == types.RedactedSecretPlaceholder)
		read(resolve(first.ID), copyPath, payload)
		return masked
	}
	edit := check(first.Name, access, secret)
	edit.Name = "renamed"
	require.NoError(t, service.Update(ctx, &edit))
	require.True(t, edit.Config.SecretAccessKey == types.RedactedSecretPlaceholder)
	edit = check("renamed", access, secret)
	edit.Config.AccessKeyID, edit.Config.SecretAccessKey = nextAccess, nextSecret
	require.NoError(t, service.Update(ctx, &edit))
	edit = check("renamed", nextAccess, nextSecret)
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_update BEFORE UPDATE ON storage_backends BEGIN SELECT RAISE(ABORT, 'write rejected'); END`).Error)
	edit.Name = "discarded"
	edit.Config.AccessKeyID, edit.Config.SecretAccessKey = access, secret
	require.ErrorContains(t, service.Update(ctx, &edit), "write rejected")
	check("renamed", nextAccess, nextSecret)
}
