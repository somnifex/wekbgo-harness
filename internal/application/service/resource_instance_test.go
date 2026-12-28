package service

import (
	"context"
	"io"
	"testing"

	"github.com/somnifex/wekbgo/internal/application/repository"
	filesvc "github.com/somnifex/wekbgo/internal/application/service/file"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestResourceCatalogSeparatesLocationsAndImageReuseByInstance(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&types.StoredResource{}))
	require.NoError(t, db.Exec(`CREATE TABLE storage_usage(object_bytes INTEGER,index_bytes INTEGER);
		INSERT INTO storage_usage VALUES(0,0);
		CREATE TABLE system_settings(key TEXT PRIMARY KEY,value TEXT)`).Error)
	catalog := NewResourceCatalog(repository.NewResourceRepository(db))
	ctx := context.Background()
	const path = "local://7/exports/shared.png"
	meta := interfaces.ResourceRegistration{StorageBackendID: "first"}
	first, err := catalog.Register(ctx, path, meta)
	require.NoError(t, err)
	scoped, err := catalog.Register(ctx, types.BuildStorageBackendPath("first", path), interfaces.ResourceRegistration{})
	require.NoError(t, err)
	require.Equal(t, first, scoped)
	second, err := catalog.Register(ctx, path, interfaces.ResourceRegistration{StorageBackendID: "second"})
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	_, err = catalog.Register(ctx, types.BuildStorageBackendPath("second", path), meta)
	require.Error(t, err)
	_, err = catalog.Register(ctx, path, interfaces.ResourceRegistration{})
	require.Error(t, err)
	storage := func(id string) interfaces.FileService {
		return filesvc.NewResourceCatalogFileService(filesvc.NewBackendScopedFileService(id, filesvc.NewLocalFileService(t.TempDir(), "")), catalog)
	}
	a, b := storage("first"), storage("second")
	data := []byte("<svg/>")
	save := func(s interfaces.FileService) string {
		t.Helper()
		ref, err := s.SaveBytes(ctx, data, "image.svg", false)
		require.NoError(t, err)
		return ref
	}
	refA, refB := save(a), save(b)
	require.NotEqual(t, refA, refB)
	require.Equal(t, refA, save(a))
	require.Equal(t, refB, save(b))
	require.ErrorIs(t, a.DeleteFile(ctx, refB), types.ErrStoredResourceNotFound)
	require.NoError(t, a.DeleteFile(ctx, refA))
	reader, err := b.GetFile(ctx, refB)
	require.NoError(t, err)
	defer reader.Close()
	actual, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, data, actual)
}
