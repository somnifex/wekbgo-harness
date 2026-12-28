package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	filesvc "github.com/somnifex/wekbgo/internal/application/service/file"
	apperrors "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	secutils "github.com/somnifex/wekbgo/internal/utils"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type StorageBackendService struct {
	repo            interfaces.StorageBackendRepository
	db              *gorm.DB
	resourceCatalog interfaces.ResourceCatalog
}

// NewStorageBackendService creates a storage backend service. The optional
// catalog keeps focused tests compatible while production uses the explicit
// constructor below.
func NewStorageBackendService(
	repo interfaces.StorageBackendRepository,
	db *gorm.DB,
	catalogs ...interfaces.ResourceCatalog,
) *StorageBackendService {
	service := &StorageBackendService{repo: repo, db: db}
	if len(catalogs) > 0 {
		service.resourceCatalog = catalogs[0]
	}
	return service
}

// NewStorageBackendServiceWithResources is the production DI constructor.
// The variadic constructor above remains convenient for focused tests that do
// not exercise resource registration.
func NewStorageBackendServiceWithResources(
	repo interfaces.StorageBackendRepository,
	db *gorm.DB,
	catalog interfaces.ResourceCatalog,
) *StorageBackendService {
	return NewStorageBackendService(repo, db, catalog)
}

func requireStorageManager(ctx context.Context) error {
	if scope, ok := types.APIKeyScopeFromContext(ctx); ok {
		if scope.IsPlatform() && scope.HasCapability(types.APIKeyCapabilityManageStorageBackends) {
			return nil
		}
	} else if types.IsSystemAdminFromContext(ctx) && types.PrincipalAuthSourceFromContext(ctx) == types.AuthSourceWeb {
		return nil
	}
	return apperrors.NewForbiddenError("storage management permission required")
}

func (s *StorageBackendService) Create(ctx context.Context, backend *types.StorageBackend) error {
	if err := requireStorageManager(ctx); err != nil {
		return err
	}
	if err := backend.Validate(); err != nil {
		return err
	}
	if err := validateStorageBackendEndpoint(backend); err != nil {
		return err
	}
	if err := s.Test(ctx, backend); err != nil {
		return apperrors.NewBadRequestError("storage connection test failed").WithDetails(secutils.SanitizeStorageConnectivityError(err))
	}
	backend.Config = backend.Config.NewSecrets()
	backend.Source, backend.IsDefault = types.StorageBackendSourceUser, false
	backend.CreatedAt = time.Now().UTC()
	backend.UpdatedAt = backend.CreatedAt
	if err := s.repo.Create(ctx, backend); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return apperrors.NewConflictError("a storage backend with this name already exists")
		}
		return err
	}
	return nil
}

func (s *StorageBackendService) Update(ctx context.Context, request *types.StorageBackend) error {
	if err := requireStorageManager(ctx); err != nil {
		return err
	}
	// Keep resolved credentials out of the caller's redacted request, even
	// when validation or persistence fails.
	incoming := *request
	existing, err := s.repo.GetByID(ctx, incoming.ID)
	if err != nil {
		return err
	}
	if existing == nil {
		return apperrors.NewNotFoundError("storage backend not found")
	}
	if existing.Source == types.StorageBackendSourceEnv {
		return apperrors.NewBadRequestError("environment storage backend is read-only")
	}
	incoming.Provider = existing.Provider
	incoming.Config = incoming.Config.NewSecrets().MergeSecrets(existing.Config)
	if incoming.Config.LocationKey(existing.Provider) != existing.Config.LocationKey(existing.Provider) {
		return apperrors.NewBadRequestError("endpoint, region, bucket and path prefix are immutable; use storage migration instead")
	}
	if incoming.Status == "" {
		incoming.Status = existing.Status
	}
	if incoming.Status == types.StorageBackendStatusDisabled && existing.Status != types.StorageBackendStatusDisabled {
		var references int64
		if existing.IsDefault {
			references++
		}
		if references == 0 {
			if err := s.db.WithContext(ctx).Model(&types.KnowledgeBase{}).Where("storage_backend_id = ?", incoming.ID).Count(&references).Error; err != nil {
				return err
			}
		}
		if references == 0 {
			if err := s.db.WithContext(ctx).Model(&types.StoredResource{}).
				Where(
					"storage_backend_id = ? AND state = ?",

					incoming.ID,
					types.ResourceStateActive,
				).
				Count(&references).Error; err != nil {
				return err
			}
		}
		if references > 0 {
			return apperrors.NewBadRequestError("a default or bound storage backend cannot be disabled")
		}
	}
	if err := incoming.Validate(); err != nil {
		return err
	}
	if err := validateStorageBackendEndpoint(&incoming); err != nil {
		return err
	}
	if err := s.Test(ctx, &incoming); err != nil {
		return apperrors.NewBadRequestError("storage connection test failed").WithDetails(secutils.SanitizeStorageConnectivityError(err))
	}
	incoming.UpdatedAt = time.Now().UTC()
	return s.repo.Update(ctx, &incoming)
}

func (s *StorageBackendService) Delete(ctx context.Context, id string) error {
	if err := requireStorageManager(ctx); err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var backend types.StorageBackend
		query := tx.Where("id = ?", id)
		if tx.Dialector.Name() == "postgres" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&backend).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NewNotFoundError("storage backend not found")
			}
			return err
		}
		if backend.Source == types.StorageBackendSourceEnv {
			return apperrors.NewBadRequestError("environment storage backend is read-only")
		}
		if backend.IsDefault {
			return apperrors.NewBadRequestError("default storage backend cannot be deleted")
		}
		var kbCount int64
		if err := tx.Model(&types.KnowledgeBase{}).Where("storage_backend_id = ?", id).Count(&kbCount).Error; err != nil {
			return err
		}
		if kbCount > 0 {
			return apperrors.NewBadRequestError(fmt.Sprintf("storage backend still has %d knowledge base(s) bound to it", kbCount))
		}
		var resourceCount int64
		if err := tx.Model(&types.StoredResource{}).
			Where("storage_backend_id = ? AND state = ?", id, types.ResourceStateActive).
			Count(&resourceCount).Error; err != nil {
			return err
		}
		if resourceCount > 0 {
			return apperrors.NewBadRequestError(fmt.Sprintf("storage backend still has %d active resource(s)", resourceCount))
		}
		return tx.Delete(&backend).Error
	})
}

func (s *StorageBackendService) SetDefault(ctx context.Context, id string) error {
	if err := requireStorageManager(ctx); err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var backend types.StorageBackend
		query := tx.Where("id = ?", id)
		if tx.Dialector.Name() == "postgres" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&backend).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NewNotFoundError("storage backend not found")
			}
			return err
		}
		if backend.Status != types.StorageBackendStatusActive {
			return apperrors.NewBadRequestError("only an active storage backend can be the default")
		}
		if backend.IsDefault {
			return nil
		}
		if err := tx.Model(&types.StorageBackend{}).Where("is_default = ?", true).Update("is_default", false).Error; err != nil {
			return err
		}
		return tx.Model(&backend).Update("is_default", true).Error
	})
}

func (s *StorageBackendService) Test(ctx context.Context, backend *types.StorageBackend) error {
	if err := requireStorageManager(ctx); err != nil {
		return err
	}
	if err := backend.Validate(); err != nil {
		return err
	}
	if err := validateStorageBackendEndpoint(backend); err != nil {
		return err
	}
	if backend.Provider == "local" {
		baseDir := strings.TrimSpace(os.Getenv("LOCAL_STORAGE_BASE_DIR"))
		if baseDir == "" {
			baseDir = "/data/files"
		}
		safeDir, err := secutils.SafeJoinUnderBase(baseDir, backend.Config.PathPrefix)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(safeDir, 0o755); err != nil {
			return fmt.Errorf("create local storage directory: %w", err)
		}
	}
	c := backend.Config
	switch backend.Provider {
	case "local":
		fileService, _, err := filesvc.NewFileServiceFromStorageConfig("local", backend.ToStorageEngineConfig(), "")
		if err != nil {
			return err
		}
		return fileService.CheckConnectivity(ctx)
	case "minio":
		return filesvc.CheckMinioConnectivity(ctx, c.Endpoint, c.AccessKeyID, c.SecretAccessKey, c.BucketName, c.UseSSL)
	case "cos":
		return filesvc.CheckCosConnectivity(ctx, c.BucketName, c.Region, c.AccessKeyID, c.SecretAccessKey)
	case "tos":
		return filesvc.CheckTosConnectivity(ctx, c.Endpoint, c.Region, c.AccessKeyID, c.SecretAccessKey, c.BucketName)
	case "s3":
		return filesvc.CheckS3ConnectivityWithOptions(ctx, c.Endpoint, c.AccessKeyID, c.SecretAccessKey, c.BucketName, c.Region, c.ForcePathStyle)
	case "oss":
		return filesvc.CheckOssConnectivity(ctx, c.Endpoint, c.Region, c.AccessKeyID, c.SecretAccessKey, c.BucketName)
	case "ks3":
		return filesvc.CheckKS3Connectivity(ctx, c.Endpoint, c.Region, c.AccessKeyID, c.SecretAccessKey, c.BucketName)
	case "obs":
		return filesvc.CheckObsConnectivity(ctx, c.Endpoint, c.Region, c.AccessKeyID, c.SecretAccessKey, c.BucketName)
	default:
		return fmt.Errorf("unsupported storage provider: %s", backend.Provider)
	}
}

func storageBackendID(id *string) string {
	if id == nil {
		return ""
	}
	return strings.TrimSpace(*id)
}

func (s *StorageBackendService) ResolveBackend(ctx context.Context, backendID, provider string) (*types.StorageBackend, error) {
	backendID = strings.TrimSpace(backendID)
	provider = strings.ToLower(strings.TrimSpace(provider))
	if backendID == "" {
		var backend types.StorageBackend
		if err := s.db.WithContext(ctx).Select("id").Where("is_default = ?", true).First(&backend).Error; err != nil {
			return nil, fmt.Errorf("default storage: %w", err)
		}
		backendID = backend.ID
	}
	if backendID != "" {
		backend, err := s.repo.GetByID(ctx, backendID)
		if err != nil {
			return nil, err
		}
		if backend == nil || backend.ID != backendID {
			return nil, fmt.Errorf("storage backend not found")
		}
		if backend.Status != types.StorageBackendStatusActive {
			return nil, fmt.Errorf("storage backend is not active")
		}
		if provider != "" && provider != backend.Provider {
			return nil, fmt.Errorf("storage provider does not match the selected instance")
		}
		// Keep the stored destination stable while accepting credential rotation.
		if backend.Source == types.StorageBackendSourceEnv {
			current := types.StorageBackendFromEnvironment()
			if current == nil || current.Provider != backend.Provider || backend.Config.LocationKey(backend.Provider) != current.Config.LocationKey(current.Provider) {
				return nil, fmt.Errorf("environment storage location changed")
			}
			{
				copy := *backend
				copy.Config.AccessKeyID = current.Config.AccessKeyID
				copy.Config.SecretAccessKey = current.Config.SecretAccessKey
				backend = &copy
			}
		}
		if err := backend.Config.ValidateForProvider(backend.Provider); err != nil {
			return nil, err
		}
		return backend, nil
	}
	return nil, fmt.Errorf("default storage backend is not configured")
}

func (s *StorageBackendService) ResolveFileService(ctx context.Context, backendID, provider, localBaseDir string) (interfaces.FileService, string, error) {
	if strings.TrimSpace(backendID) == "" {
		return nil, "", fmt.Errorf("file access requires a storage backend ID")
	}
	backend, err := s.ResolveBackend(ctx, backendID, provider)
	if err != nil {
		return nil, "", err
	}
	if backend != nil {
		inner, provider, err := filesvc.NewFileServiceFromStorageConfig(backend.Provider, backend.ToStorageEngineConfig(), localBaseDir)
		if err != nil {
			return nil, provider, err
		}
		scoped := filesvc.NewBackendScopedFileService(backend.ID, inner)
		return filesvc.NewResourceCatalogFileService(scoped, s.resourceCatalog), provider, nil
	}
	return nil, "", fmt.Errorf("storage backend is unavailable")
}

func validateStorageBackendEndpoint(backend *types.StorageBackend) error {
	if backend.Provider == "local" {
		return nil
	}
	endpoint := strings.TrimSpace(backend.Config.Endpoint)
	if backend.Provider == "cos" || endpoint == "" {
		return nil
	}
	if !strings.Contains(endpoint, "://") {
		scheme := "https://"
		if backend.Provider == "minio" && !backend.Config.UseSSL {
			scheme = "http://"
		}
		endpoint = scheme + endpoint
	}
	if err := secutils.ValidateURLForSSRF(endpoint); err != nil {
		return apperrors.NewBadRequestError("storage endpoint failed SSRF validation").WithDetails(err.Error())
	}
	return nil
}

var (
	_ interfaces.StorageBackendService  = (*StorageBackendService)(nil)
	_ interfaces.StorageBackendResolver = (*StorageBackendService)(nil)
)

// InitializeStorage records the initial location once. Credentials stay in the environment.
func InitializeStorage(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("LOCK TABLE storage_backends IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
				return err
			}
		}
		var n int64
		if err := tx.Model(&types.StorageBackend{}).Where("is_default = ?", true).Count(&n).Error; err != nil || n > 0 {
			return err
		}
		b := types.StorageBackendFromEnvironment()
		if b == nil {
			return errors.New("unsupported storage provider")
		}
		if err := b.Validate(); err != nil {
			return err
		}
		b.IsDefault = true
		b.Config.AccessKeyID = ""
		b.Config.SecretAccessKey = ""
		return tx.Create(b).Error
	})
}
