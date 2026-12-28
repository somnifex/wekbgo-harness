package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
)

// The digest belongs to one live session. A later challenge supersedes it.
func (r *userRepository) SaveClosureProof(ctx context.Context, user *types.User, session, digest string) error {
	now := time.Now().UTC()
	result := r.db.WithContext(ctx).Exec(`UPDATE auth_tokens SET close_digest=?,close_expires_at=?
 WHERE id=? AND user_id=? AND token_type='access_token' AND NOT is_revoked AND expires_at>?
 AND EXISTS(SELECT 1 FROM users WHERE id=? AND is_active AND deleted_at IS NULL AND password_hash=? AND oidc_subject=? AND oidc_issuer=?)`, digest, now.Add(3*time.Minute), session, user.ID, now, user.ID, user.PasswordHash, user.OIDCSubject, user.OIDCIssuer)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return types.ErrReauthentication
	}
	return nil
}

func (r *userRepository) CloseAccount(ctx context.Context, proof types.AccountClosure) error {
	uid := proof.UserID
	if uid == "" || proof.SessionID == "" || proof.Proof == "" {
		return types.ErrReauthentication
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		admins, err := lockSystemAdmins(tx)
		if err != nil {
			return err
		}
		var user types.User
		if err := lockUserRows(tx).Where("id=? AND is_active", uid).Take(&user).Error; err != nil {
			return types.ErrReauthentication
		}
		now := time.Now().UTC()
		result := tx.Exec(`UPDATE auth_tokens SET close_digest=NULL,close_expires_at=NULL WHERE id=? AND user_id=? AND token_type='access_token' AND NOT is_revoked AND expires_at>? AND close_digest=? AND close_expires_at>?`, proof.SessionID, uid, now, proof.Proof, now)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return types.ErrReauthentication
		}
		blockers := &types.ClosureBlockers{LastAdmin: user.IsSystemAdmin && activeSystemAdminCount(admins) <= 1, KnowledgeBases: []string{}, APIKeys: []uint64{}}
		// Lock every affected policy in the same order as the revocation trigger.
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec(`SELECT p.kb_id FROM kb_permissions p WHERE p.kb_id IN (SELECT kb_id FROM kb_owners WHERE user_id=? UNION SELECT kb_id FROM kb_user_grants WHERE user_id=?) ORDER BY p.kb_id FOR UPDATE OF p`, uid, uid).Error; err != nil {
				return err
			}
		}
		if err := tx.Raw(`SELECT o.kb_id FROM kb_owners o JOIN knowledge_bases k ON k.id=o.kb_id AND k.deleted_at IS NULL
 WHERE o.user_id=?
 AND NOT EXISTS (SELECT 1 FROM kb_owners other JOIN users u ON u.id=other.user_id AND u.is_active AND u.deleted_at IS NULL WHERE other.kb_id=o.kb_id AND other.user_id<>?) ORDER BY o.kb_id`, uid, uid).Scan(&blockers.KnowledgeBases).Error; err != nil {
			return err
		}
		if blockers.LastAdmin || len(blockers.KnowledgeBases) > 0 || len(blockers.APIKeys) > 0 {
			return blockers
		}
		for _, query := range []string{
			"UPDATE auth_tokens SET is_revoked=true,close_digest=NULL,close_expires_at=NULL WHERE user_id=?",
			"DELETE FROM user_kb_pins WHERE user_id=?",
			"DELETE FROM user_resource_favorites WHERE user_id=?",
			"UPDATE api_keys SET owner_id=NULL WHERE owner_id=?",
		} {
			if err := tx.Exec(query, uid).Error; err != nil {
				return err
			}
		}
		alias := "closed-" + uuid.NewString()
		now = time.Now().UTC()
		// The account lifecycle trigger removes memberships and advances each revision.
		if err := tx.Model(&user).Updates(map[string]any{"username": alias, "email": alias + "@invalid.invalid", "password_hash": "", "avatar": "", "preferences": "{}", "is_system_admin": false, "is_active": false, "oidc_subject": "", "oidc_issuer": "", "deleted_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO audit_logs(actor_user_id,action,target_type,target_id,scope_type) VALUES (?,'account.close','user',?,'system')`, uid, uid).Error
	})
}
