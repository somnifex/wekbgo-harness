package service

import (
	"context"
	"fmt"

	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
)

// 快照不参与日常资源查询。另存引用可避免删除文档时解压所有历史内容。
func retainVersionResources(ctx context.Context, tx *gorm.DB, id string, number int, chunks []types.Chunk) error {
	infos := make([]string, 0, len(chunks))
	for _, c := range chunks {
		if c.ImageInfo != "" {
			infos = append(infos, c.ImageInfo)
		}
	}
	paths := []string{}
	for _, ref := range collectImageURLs(ctx, infos) {
		if isStoredImageURL(ref) {
			paths = append(paths, ref)
		}
	}
	return requireChanged(tx.Exec("UPDATE knowledge_versions SET image_paths=? WHERE knowledge_id=? AND version_number=?", documentArray(tx, paths), id, number))
}

func versionPaths(ctx context.Context, db *gorm.DB, ids []string) ([]string, error) {
	if db == nil || len(ids) == 0 {
		return nil, nil
	}
	var refs []string
	if db.Dialector.Name() == "sqlite" {
		err := db.WithContext(ctx).Raw(`WITH versions AS (SELECT file_path,image_paths FROM knowledge_versions WHERE knowledge_id IN ? AND snapshot IS NOT NULL)
 SELECT file_path FROM versions WHERE file_path<>'' UNION SELECT value FROM versions,json_each(image_paths) WHERE value<>''`, ids).Scan(&refs).Error
		return refs, err
	}
	err := db.WithContext(ctx).Raw(`SELECT DISTINCT ref FROM knowledge_versions v CROSS JOIN LATERAL unnest(array_prepend(file_path,image_paths)) AS ref
 WHERE knowledge_id IN ? AND snapshot IS NOT NULL AND ref<>''`, ids).Scan(&refs).Error
	return refs, err
}

func (s *knowledgeService) checkVersionStorage(ctx context.Context, source, target *types.KnowledgeBase, ids []string) error {
	paths, err := versionPaths(ctx, s.db, ids)
	if err != nil {
		return err
	}
	for _, path := range paths {
		_, resource := types.ParseResourcePath(path)
		_, _, scoped := types.ParseStorageBackendPath(path)
		if !resource && !scoped && storageBackendID(source.StorageBackendID) != storageBackendID(target.StorageBackendID) {
			return fmt.Errorf("历史文件需要先迁移存储")
		}
		if _, err := s.resolveFileServiceForPath(ctx, target, path); err != nil {
			return err
		}
	}
	return nil
}

// 重新解析时仍由原文档持有历史文件的资源绑定。
func (s *knowledgeService) unarchivedImages(ctx context.Context, id string, refs []string) ([]string, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	archived, err := versionPaths(ctx, s.db, []string{id})
	if err != nil {
		return nil, err
	}
	retained := make(map[string]bool, len(archived))
	for _, ref := range archived {
		retained[ref] = true
	}
	out := refs[:0]
	for _, ref := range refs {
		if !retained[ref] {
			out = append(out, ref)
		}
	}
	return out, nil
}
