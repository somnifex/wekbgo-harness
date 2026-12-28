package repository

import (
	"context"
	"errors"
	"time"

	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type resourceRepository struct{ db *gorm.DB }

// NewResourceRepository creates the persistence adapter for resource metadata.
func NewResourceRepository(db *gorm.DB) interfaces.ResourceRepository {
	return &resourceRepository{db: db}
}

func (r *resourceRepository) Create(ctx context.Context, resource *types.StoredResource) error {
	err := r.db.WithContext(ctx).Create(resource).Error
	var state interface{ SQLState() string }
	if errors.As(err, &state) && state.SQLState() == "P5070" {
		return types.NewStorageQuotaExceededError()
	}
	return err
}

func (r *resourceRepository) GetByID(ctx context.Context, id string) (*types.StoredResource, error) {
	var resource types.StoredResource
	err := r.db.WithContext(ctx).Where("id = ? AND state = ?", id, types.ResourceStateActive).First(&resource).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &resource, err
}

func (r *resourceRepository) GetByHandle(ctx context.Context, handle string) (*types.StoredResource, error) {
	var resource types.StoredResource
	err := r.db.WithContext(ctx).
		Where("handle = ? AND state = ?", handle, types.ResourceStateActive).
		First(&resource).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &resource, err
}

func (r *resourceRepository) GetByLocation(
	ctx context.Context,

	locationHash string,
) (*types.StoredResource, error) {
	var resource types.StoredResource
	err := r.db.WithContext(ctx).
		Where(
			"location_hash = ? AND state = ?",

			locationHash,
			types.ResourceStateActive,
		).
		First(&resource).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &resource, err
}

// GetActiveByContentHash 只在指定实例内复用最早登记的有效持久文件。
func (r *resourceRepository) GetActiveByContentHash(
	ctx context.Context,

	backendID, contentHash string,
) (*types.StoredResource, error) {
	var resource types.StoredResource
	err := r.db.WithContext(ctx).
		Where(
			"storage_backend_id = ? AND lifecycle = ? AND content_hash = ? AND content_hash <> '' "+
				"AND state = ? AND deleted_at IS NULL",
			backendID, types.ResourceLifecyclePersistent,
			contentHash,
			types.ResourceStateActive,
		).
		Order("created_at ASC, id ASC").
		First(&resource).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &resource, err
}

func (r *resourceRepository) MarkDeleted(ctx context.Context, id string) error {
	return r.db.WithContext(ctx).Model(&types.StoredResource{}).Where("id = ?", id).
		Updates(map[string]interface{}{"state": types.ResourceStateDeleted, "deleted_at": time.Now().UTC()}).Error
}

func (r *resourceRepository) CreateBinding(ctx context.Context, binding *types.ResourceBinding) error {
	if binding == nil || binding.ResourceID == "" {
		return errors.New("资源绑定缺少资源标识")
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var resource types.StoredResource
		// 与资源清理共用行锁，禁止在检查引用后又给已删除文件添加所有者。
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND state = ?", binding.ResourceID, types.ResourceStateActive).
			First(&resource).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return types.ErrStoredResourceNotFound
		}
		if err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(binding).Error
	})
}

// DeleteBinding removes one owner's claim on a resource. Deleting a claim that
// was never recorded is not an error: callers release optimistically, from a
// content scan that cannot know which references were bound.
func (r *resourceRepository) DeleteBinding(ctx context.Context, resourceID, ownerType, ownerID string) error {
	return r.db.WithContext(ctx).
		Where("resource_id = ? AND owner_type = ? AND owner_id = ?", resourceID, ownerType, ownerID).
		Delete(&types.ResourceBinding{}).Error
}

func (r *resourceRepository) CountBindings(ctx context.Context, resourceID string) (int64, error) {
	var count int64
	err := r.db.WithContext(ctx).Model(&types.ResourceBinding{}).
		Where("resource_id = ?", resourceID).
		Count(&count).Error
	return count, err
}

func (r *resourceRepository) ListHandlesByOwner(
	ctx context.Context, ownerType string, ownerIDs, relations []string,
) ([]string, error) {
	if ownerType == "" || len(ownerIDs) == 0 || len(relations) == 0 {
		return nil, nil
	}
	var handles []string
	err := r.db.WithContext(ctx).
		Table("resource_bindings AS b").
		Joins("JOIN resources AS r ON r.id = b.resource_id AND r.state = ?", types.ResourceStateActive).
		Where("b.owner_type = ? AND b.owner_id IN ? AND b.relation IN ?", ownerType, ownerIDs, relations).
		Distinct("r.handle").
		Pluck("r.handle", &handles).Error
	return handles, err
}

func (r *resourceRepository) CreateGrant(ctx context.Context, grant *types.ResourceAccessGrant) error {
	return r.db.WithContext(ctx).Create(grant).Error
}

func (r *resourceRepository) GetValidGrant(
	ctx context.Context,
	tokenHash string,
	now time.Time,
) (*types.ResourceAccessGrant, error) {
	var grant types.ResourceAccessGrant
	err := r.db.WithContext(ctx).
		Where("token_hash = ? AND revoked_at IS NULL AND expires_at > ?", tokenHash, now.UTC()).
		First(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &grant, err
}

// DeleteExpiredGrants drops grants that are past their expiry. A revoked grant
// is kept until then on purpose: it is the tombstone that stops a token derived
// for the same resource and window from re-creating the row and reviving access.
func (r *resourceRepository) DeleteExpiredGrants(ctx context.Context, before time.Time) error {
	return r.db.WithContext(ctx).
		Where("expires_at <= ?", before.UTC()).
		Delete(&types.ResourceAccessGrant{}).Error
}

func (r *resourceRepository) CheckCapacity(ctx context.Context, delta int64) error {
	return CheckStorageCapacity(ctx, r.db, delta)
}

// CheckStorageCapacity performs the quota check on the caller's transaction.
func CheckStorageCapacity(ctx context.Context, db *gorm.DB, delta int64) error {
	if delta <= 0 {
		return nil
	}
	var allowed bool
	if err := db.WithContext(ctx).Raw(`SELECT coalesce(quota,0)=0 OR object_bytes+index_bytes<=quota-? FROM storage_usage LEFT JOIN (SELECT CAST(CAST(value AS TEXT) AS bigint)*1048576 AS quota FROM system_settings WHERE key='storage.quota_mb') q ON true`, delta).Scan(&allowed).Error; err != nil {
		return err
	}
	if !allowed {
		return types.NewStorageQuotaExceededError()
	}
	return nil
}
