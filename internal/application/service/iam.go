package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/somnifex/wekbgo/internal/application/access"
	"github.com/somnifex/wekbgo/internal/application/access/policy"
	apperrors "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type iamService struct {
	db       *gorm.DB
	auditSvc interfaces.AuditLogService
}

func NewIAMService(db *gorm.DB, auditSvc interfaces.AuditLogService) interfaces.IAMService {
	return &iamService{db: db, auditSvc: auditSvc}
}

func (s *iamService) resolveActor(ctx context.Context) (*access.IAMActor, error) {
	actor, err := access.ResolveIAMActor(ctx, s.db)
	if err != nil {
		if errors.Is(err, access.ErrUnauthorized) {
			return nil, apperrors.NewUnauthorizedError("unauthorized")
		}
		return nil, err
	}
	return actor, nil
}

func (s *iamService) emitAudit(ctx context.Context, actor *access.IAMActor, action types.AuditAction, scopeType, scopeID, targetType, targetID, targetUserID string, details any) {
	if s.auditSvc == nil {
		return
	}
	raw, _ := json.Marshal(details)
	actorID := ""
	actorRole := ""
	if actor != nil {
		actorID = actor.ActorUserID
		actorRole = actor.ActorRole
	}
	_ = s.auditSvc.Log(ctx, &types.AuditLog{
		ActorUserID:  actorID,
		ActorRole:    actorRole,
		Action:       action,
		ScopeType:    scopeType,
		ScopeID:      scopeID,
		TargetType:   targetType,
		TargetID:     targetID,
		TargetUserID: targetUserID,
		Outcome:      types.AuditOutcomeSuccess,
		Details:      types.JSON(raw),
	})
}

func (s *iamService) PermissionCatalog(ctx context.Context) ([]policy.ActionDefinition, error) {
	if _, isKey := types.APIKeyScopeFromContext(ctx); isKey {
		actor, err := s.resolveActor(ctx)
		if err != nil {
			return nil, err
		}
		if !actor.Can(policy.IAMPermissionRead) {
			return nil, apperrors.NewForbiddenError("permission denied")
		}
	} else if types.CallerFromContext(ctx).UserID == "" {
		return nil, apperrors.NewUnauthorizedError("unauthorized")
	}
	return policy.ActionCatalog(), nil
}

func (s *iamService) MyIAMSummary(ctx context.Context) (*interfaces.IAMSummary, error) {
	actor, err := s.resolveActor(ctx)
	if err != nil {
		return nil, err
	}
	allowed := make([]string, 0, len(actor.AllowedActions))
	canAccessIAM := actor.IsSystemAdmin
	for act, ok := range actor.AllowedActions {
		if !ok {
			continue
		}
		allowed = append(allowed, string(act))
		if policy.IsIAMAction(act) {
			canAccessIAM = true
		}
	}
	sort.Strings(allowed)
	delegable := make([]string, 0, len(actor.DelegableActions))
	for act, ok := range actor.DelegableActions {
		if ok {
			delegable = append(delegable, string(act))
		}
	}
	sort.Strings(delegable)
	return &interfaces.IAMSummary{
		IsSystemAdmin:    actor.IsSystemAdmin,
		AllowedActions:   allowed,
		DelegableActions: delegable,
		HasAllScope:      actor.HasAllScope,
		CanAccessIAM:     canAccessIAM,
	}, nil
}

func (s *iamService) ListRoles(ctx context.Context, kind string, status string, keyword string) ([]interfaces.RoleDetail, error) {
	actor, err := s.resolveActor(ctx)
	if err != nil {
		return nil, err
	}
	// Allow IAM role readers, and also allow web users to list active business/hybrid roles for KB grant selection.
	isWebUser := types.PrincipalAuthSourceFromContext(ctx) == types.AuthSourceWeb && types.CallerFromContext(ctx).UserID != ""
	hasIAMRead := actor.Can(policy.IAMRoleRead)
	if !hasIAMRead && !isWebUser {
		return nil, apperrors.NewForbiddenError("permission denied")
	}
	q := s.db.WithContext(ctx).Model(&types.Role{}).Order("created_at DESC")
	if k := strings.TrimSpace(kind); k != "" {
		q = q.Where("kind = ?", k)
	}
	if st := strings.TrimSpace(status); st != "" {
		q = q.Where("status = ?", st)
	}
	if !hasIAMRead {
		q = q.Where("status = ? AND kind IN ?", types.RoleStatusActive, []string{string(types.RoleKindBusiness), string(types.RoleKindHybrid)})
	}
	if kw := strings.TrimSpace(keyword); kw != "" {
		pattern := "%" + strings.ToLower(kw) + "%"
		q = q.Where("LOWER(code) LIKE ? OR LOWER(name) LIKE ?", pattern, pattern)
	}
	var roles []types.Role
	if err := q.Find(&roles).Error; err != nil {
		return nil, err
	}
	out := make([]interfaces.RoleDetail, 0, len(roles))
	for _, r := range roles {
		if hasIAMRead && !actor.CanManageResource("role", r.ID) {
			continue
		}
		detail, err := s.hydrateRoleDetail(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, *detail)
	}
	return out, nil
}

func (s *iamService) GetRole(ctx context.Context, roleID string) (*interfaces.RoleDetail, error) {
	actor, err := s.resolveActor(ctx)
	if err != nil {
		return nil, err
	}
	if !actor.Can(policy.IAMRoleRead) || !actor.CanManageResource("role", roleID) {
		return nil, apperrors.NewForbiddenError("permission denied")
	}
	var role types.Role
	if err := s.db.WithContext(ctx).Where("id = ?", strings.TrimSpace(roleID)).First(&role).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NewNotFoundError("role not found")
		}
		return nil, err
	}
	return s.hydrateRoleDetail(ctx, role)
}

func (s *iamService) hydrateRoleDetail(ctx context.Context, role types.Role) (*interfaces.RoleDetail, error) {
	var perms []types.RolePermission
	if err := s.db.WithContext(ctx).Where("role_id = ?", role.ID).Order("action ASC").Find(&perms).Error; err != nil {
		return nil, err
	}
	var scopes []types.RoleManagementScope
	if err := s.db.WithContext(ctx).Where("role_id = ?", role.ID).Order("resource_type ASC, resource_id ASC").Find(&scopes).Error; err != nil {
		return nil, err
	}
	var userCnt, kbCnt, saCnt int64
	_ = s.db.WithContext(ctx).Model(&types.UserRole{}).Where("role_id = ? AND revoked_at IS NULL", role.ID).Count(&userCnt).Error
	_ = s.db.WithContext(ctx).Model(&types.KBRoleGrant{}).Where("role_id = ?", role.ID).Count(&kbCnt).Error
	_ = s.db.WithContext(ctx).Model(&types.ServiceAccountRole{}).Where("role_id = ? AND revoked_at IS NULL", role.ID).Count(&saCnt).Error
	return &interfaces.RoleDetail{
		Role:              role,
		Permissions:       perms,
		Scopes:            scopes,
		UserCount:         userCnt,
		KBGrantCount:      kbCnt,
		ServiceAccountCnt: saCnt,
	}, nil
}

func validateRoleKind(kind types.RoleKind) bool {
	switch kind {
	case types.RoleKindBusiness, types.RoleKindIAM, types.RoleKindHybrid:
		return true
	default:
		return false
	}
}

func validateRolePermissions(actor *access.IAMActor, kind types.RoleKind, inputs []interfaces.RolePermissionInput) ([]types.RolePermission, error) {
	seen := make(map[string]struct{}, len(inputs))
	out := make([]types.RolePermission, 0, len(inputs))
	for _, in := range inputs {
		actStr := strings.TrimSpace(in.Action)
		if actStr == "" {
			return nil, apperrors.NewBadRequestError("permission action cannot be empty")
		}
		if policy.IsForbiddenSystemAction(actStr) {
			return nil, apperrors.NewForbiddenError("system reserved action cannot be assigned to roles: " + actStr)
		}
		act := policy.Action(actStr)
		def, ok := policy.LookupAction(act)
		if !ok || !def.Assignable {
			return nil, apperrors.NewBadRequestError("invalid or non-assignable action: " + actStr)
		}
		if !in.Allowed && !in.Delegable {
			continue
		}
		if in.Delegable && !def.Delegable {
			return nil, apperrors.NewBadRequestError("action is not delegable: " + actStr)
		}
		if kind == types.RoleKindBusiness && policy.IsIAMAction(act) {
			return nil, apperrors.NewBadRequestError("business role cannot include IAM action: " + actStr)
		}
		if kind == types.RoleKindIAM && policy.IsKBAction(act) && in.Allowed {
			return nil, apperrors.NewBadRequestError("IAM role cannot directly allow knowledge base action (use delegable only or hybrid role): " + actStr)
		}
		if !actor.CanDelegate(act) {
			return nil, apperrors.NewForbiddenError("action exceeds delegation ceiling: " + actStr)
		}
		if _, dup := seen[actStr]; dup {
			continue
		}
		seen[actStr] = struct{}{}
		out = append(out, types.RolePermission{
			Action:    actStr,
			Allowed:   in.Allowed,
			Delegable: in.Delegable,
		})
	}
	return out, nil
}

func validateRoleScopes(actor *access.IAMActor, kind types.RoleKind, inputs []interfaces.RoleScopeInput) ([]types.RoleManagementScope, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	if kind == types.RoleKindBusiness {
		return nil, apperrors.NewBadRequestError("business role cannot define management scopes")
	}
	seen := make(map[string]struct{}, len(inputs))
	out := make([]types.RoleManagementScope, 0, len(inputs))
	for _, in := range inputs {
		rt := strings.ToLower(strings.TrimSpace(in.ResourceType))
		rid := strings.TrimSpace(in.ResourceID)
		switch rt {
		case "all":
			rid = ""
			if !actor.IsSystemAdmin && !actor.HasAllScope {
				return nil, apperrors.NewForbiddenError("cannot grant global management scope")
			}
		case "user", "role", "knowledge_base":
			if rid == "" {
				return nil, apperrors.NewBadRequestError("resource_id is required for scope type: " + rt)
			}
			if !actor.CanManageResource(rt, rid) {
				return nil, apperrors.NewForbiddenError("management scope exceeds caller authority: " + rt + ":" + rid)
			}
		default:
			return nil, apperrors.NewBadRequestError("invalid management scope resource_type: " + rt)
		}
		key := rt + ":" + rid
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, types.RoleManagementScope{
			ResourceType: rt,
			ResourceID:   rid,
			CreatedBy:    actor.ActorUserID,
		})
	}
	return out, nil
}

func (s *iamService) checkSharedRoleMutationAllowed(ctx context.Context, actor *access.IAMActor, roleID string) error {
	if actor.IsSystemAdmin || actor.HasAllScope {
		return nil
	}
	var userIDs []string
	if err := s.db.WithContext(ctx).Table("user_roles").Where("role_id = ? AND revoked_at IS NULL", roleID).Pluck("user_id", &userIDs).Error; err != nil {
		return err
	}
	for _, uid := range userIDs {
		if !actor.CanManageResource("user", uid) {
			return apperrors.NewForbiddenError("role is assigned to users outside your management scope")
		}
	}
	var kbIDs []string
	if err := s.db.WithContext(ctx).Table("kb_role_grants").Where("role_id = ?", roleID).Pluck("kb_id", &kbIDs).Error; err != nil {
		return err
	}
	for _, kbID := range kbIDs {
		if !actor.CanManageResource("knowledge_base", kbID) {
			return apperrors.NewForbiddenError("role is granted on knowledge bases outside your management scope")
		}
	}
	return nil
}

func (s *iamService) actorHoldsRole(ctx context.Context, actor *access.IAMActor, roleID string) (bool, error) {
	if actor == nil || actor.ActorUserID == "" || actor.HolderType != types.HolderTypeUser {
		return false, nil
	}
	var cnt int64
	err := s.db.WithContext(ctx).Model(&types.UserRole{}).
		Where("user_id = ? AND role_id = ? AND revoked_at IS NULL", actor.ActorUserID, roleID).
		Count(&cnt).Error
	return cnt > 0, err
}

func (s *iamService) CreateRole(ctx context.Context, req interfaces.CreateRoleRequest) (*interfaces.RoleDetail, error) {
	actor, err := s.resolveActor(ctx)
	if err != nil {
		return nil, err
	}
	if !actor.Can(policy.IAMRoleCreate) {
		return nil, apperrors.NewForbiddenError("permission denied")
	}
	code := strings.TrimSpace(req.Code)
	name := strings.TrimSpace(req.Name)
	if code == "" || name == "" {
		return nil, apperrors.NewBadRequestError("role code and name are required")
	}
	if !validateRoleKind(req.Kind) {
		return nil, apperrors.NewBadRequestError("invalid role kind")
	}
	perms, err := validateRolePermissions(actor, req.Kind, req.Permissions)
	if err != nil {
		return nil, err
	}
	scopes, err := validateRoleScopes(actor, req.Kind, req.Scopes)
	if err != nil {
		return nil, err
	}

	role := types.Role{
		ID:              uuid.NewString(),
		Code:            code,
		Name:            name,
		Description:     strings.TrimSpace(req.Description),
		Kind:            req.Kind,
		Status:          types.RoleStatusActive,
		AssignableToKey: req.AssignableToKey,
		Revision:        1,
		CreatedBy:       actor.ActorUserID,
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var exists int64
		if err := tx.Model(&types.Role{}).Where("code = ?", code).Count(&exists).Error; err != nil {
			return err
		}
		if exists > 0 {
			return apperrors.NewConflictError("role code already exists")
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		for i := range perms {
			perms[i].RoleID = role.ID
		}
		if len(perms) > 0 {
			if err := tx.Create(&perms).Error; err != nil {
				return err
			}
		}
		for i := range scopes {
			scopes[i].ID = uuid.NewString()
			scopes[i].RoleID = role.ID
		}
		if len(scopes) > 0 {
			if err := tx.Create(&scopes).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.emitAudit(ctx, actor, types.AuditActionIAMRoleCreated, "iam", role.ID, "role", role.ID, "", map[string]any{
		"code":              role.Code,
		"name":              role.Name,
		"kind":              role.Kind,
		"assignable_to_key": role.AssignableToKey,
		"permission_count":  len(perms),
		"scope_count":       len(scopes),
	})
	return s.hydrateRoleDetail(ctx, role)
}

func (s *iamService) UpdateRole(ctx context.Context, roleID string, req interfaces.UpdateRoleRequest) (*interfaces.RoleDetail, error) {
	actor, err := s.resolveActor(ctx)
	if err != nil {
		return nil, err
	}
	roleID = strings.TrimSpace(roleID)
	basic := req.Name != nil || req.Description != nil || req.Kind != nil || req.AssignableToKey != nil
	grants := req.Permissions != nil || req.Scopes != nil
	if !basic && !grants {
		return nil, apperrors.NewBadRequestError("role update is empty")
	}
	if !actor.CanManageResource("role", roleID) || (basic && !actor.Can(policy.IAMRoleUpdate)) || (grants && !actor.Can(policy.IAMRolePermissionManage)) {
		return nil, apperrors.NewForbiddenError("permission denied")
	}
	if grants && !actor.IsSystemAdmin {
		if holds, err := s.actorHoldsRole(ctx, actor, roleID); err != nil {
			return nil, err
		} else if holds {
			return nil, apperrors.NewForbiddenError("cannot modify permissions of a role assigned to yourself")
		}
	}
	if err := s.checkSharedRoleMutationAllowed(ctx, actor, roleID); err != nil {
		return nil, err
	}
	var role types.Role
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", roleID).First(&role).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NewNotFoundError("role not found")
			}
			return err
		}
		if req.Revision > 0 && req.Revision != role.Revision {
			return apperrors.NewConflictError("role revision conflict, please reload")
		}
		if req.Name != nil {
			name := strings.TrimSpace(*req.Name)
			if name == "" {
				return apperrors.NewBadRequestError("role name cannot be empty")
			}
			role.Name = name
		}
		if req.Description != nil {
			role.Description = strings.TrimSpace(*req.Description)
		}
		if req.Kind != nil {
			if !validateRoleKind(*req.Kind) {
				return apperrors.NewBadRequestError("invalid role kind")
			}
			if *req.Kind != role.Kind && (req.Permissions == nil || req.Scopes == nil) {
				return apperrors.NewBadRequestError("changing role kind requires permissions and scopes")
			}
			role.Kind = *req.Kind
		}
		if req.AssignableToKey != nil {
			role.AssignableToKey = *req.AssignableToKey
		}
		if req.Permissions != nil {
			perms, err := validateRolePermissions(actor, role.Kind, req.Permissions)
			if err != nil {
				return err
			}
			if err := tx.Where("role_id = ?", roleID).Delete(&types.RolePermission{}).Error; err != nil {
				return err
			}
			for i := range perms {
				perms[i].RoleID = roleID
			}
			if len(perms) > 0 {
				if err := tx.Create(&perms).Error; err != nil {
					return err
				}
			}
		}
		if req.Scopes != nil {
			scopes, err := validateRoleScopes(actor, role.Kind, req.Scopes)
			if err != nil {
				return err
			}
			if err := tx.Where("role_id = ?", roleID).Delete(&types.RoleManagementScope{}).Error; err != nil {
				return err
			}
			for i := range scopes {
				scopes[i].ID = uuid.NewString()
				scopes[i].RoleID = roleID
			}
			if len(scopes) > 0 {
				if err := tx.Create(&scopes).Error; err != nil {
					return err
				}
			}
		}
		role.Revision++
		return tx.Model(&role).Updates(map[string]any{
			"name":              role.Name,
			"description":       role.Description,
			"kind":              role.Kind,
			"assignable_to_key": role.AssignableToKey,
			"revision":          role.Revision,
			"updated_at":        time.Now().UTC(),
		}).Error
	})
	if err != nil {
		return nil, err
	}
	if basic {
		s.emitAudit(ctx, actor, types.AuditActionIAMRoleUpdated, "iam", role.ID, "role", role.ID, "", map[string]any{
			"name":              role.Name,
			"kind":              role.Kind,
			"assignable_to_key": role.AssignableToKey,
			"revision":          role.Revision,
		})
	}
	if req.Permissions != nil {
		s.emitAudit(ctx, actor, types.AuditActionIAMRolePermissionsSet, "iam", role.ID, "role", role.ID, "", map[string]any{"permission_count": len(req.Permissions), "revision": role.Revision})
	}
	if req.Scopes != nil {
		s.emitAudit(ctx, actor, types.AuditActionIAMRoleScopesSet, "iam", role.ID, "role", role.ID, "", map[string]any{"scope_count": len(req.Scopes), "revision": role.Revision})
	}
	return s.hydrateRoleDetail(ctx, role)
}

func (s *iamService) SetRoleStatus(ctx context.Context, roleID string, status types.RoleStatus) (*interfaces.RoleDetail, error) {
	actor, err := s.resolveActor(ctx)
	if err != nil {
		return nil, err
	}
	roleID = strings.TrimSpace(roleID)
	required := policy.IAMRoleDisable
	if status == types.RoleStatusActive {
		required = policy.IAMRoleEnable
	} else if status != types.RoleStatusDisabled {
		return nil, apperrors.NewBadRequestError("invalid role status")
	}
	if !actor.Can(required) || !actor.CanManageResource("role", roleID) {
		return nil, apperrors.NewForbiddenError("permission denied")
	}
	if err := s.checkSharedRoleMutationAllowed(ctx, actor, roleID); err != nil {
		return nil, err
	}
	var role types.Role
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", roleID).First(&role).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NewNotFoundError("role not found")
			}
			return err
		}
		role.Status = status
		role.Revision++
		return tx.Model(&role).Updates(map[string]any{
			"status":     status,
			"revision":   role.Revision,
			"updated_at": time.Now().UTC(),
		}).Error
	})
	if err != nil {
		return nil, err
	}
	s.emitAudit(ctx, actor, types.AuditActionIAMRoleStatusChanged, "iam", role.ID, "role", role.ID, "", map[string]any{
		"status":   status,
		"revision": role.Revision,
	})
	return s.hydrateRoleDetail(ctx, role)
}

func (s *iamService) DeleteRole(ctx context.Context, roleID string) error {
	actor, err := s.resolveActor(ctx)
	if err != nil {
		return err
	}
	roleID = strings.TrimSpace(roleID)
	if !actor.Can(policy.IAMRoleDelete) || !actor.CanManageResource("role", roleID) {
		return apperrors.NewForbiddenError("permission denied")
	}
	if err := s.checkSharedRoleMutationAllowed(ctx, actor, roleID); err != nil {
		return err
	}
	now := time.Now().UTC()
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var role types.Role
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", roleID).First(&role).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NewNotFoundError("role not found")
			}
			return err
		}
		users := tx.Model(&types.UserRole{}).Select("id").Where("role_id = ?", roleID)
		services := tx.Model(&types.ServiceAccountRole{}).Select("id").Where("role_id = ?", roleID)
		if err := detachCredentialRoles(tx, users, services); err != nil {
			return err
		}
		if err := tx.Model(&types.UserRole{}).Where("role_id = ? AND revoked_at IS NULL", roleID).
			Updates(map[string]any{"revoked_at": &now, "revoked_by": actor.ActorUserID}).Error; err != nil {
			return err
		}
		if err := tx.Model(&types.ServiceAccountRole{}).Where("role_id = ? AND revoked_at IS NULL", roleID).
			Updates(map[string]any{"revoked_at": &now, "revoked_by": actor.ActorUserID}).Error; err != nil {
			return err
		}
		if err := tx.Where("role_id = ?", roleID).Delete(&types.KBRoleGrant{}).Error; err != nil {
			return err
		}
		if err := tx.Where("role_id = ?", roleID).Delete(&types.RoleManagementScope{}).Error; err != nil {
			return err
		}
		return tx.Delete(&role).Error
	})
	if err != nil {
		return err
	}
	s.emitAudit(ctx, actor, types.AuditActionIAMRoleDeleted, "iam", roleID, "role", roleID, "", map[string]any{"role_id": roleID})
	return nil
}

func (s *iamService) SetRolePermissions(ctx context.Context, roleID string, permsInput []interfaces.RolePermissionInput) (*interfaces.RoleDetail, error) {
	if permsInput == nil {
		return nil, apperrors.NewBadRequestError("permissions are required")
	}
	return s.UpdateRole(ctx, roleID, interfaces.UpdateRoleRequest{Permissions: permsInput})
}

func (s *iamService) SetRoleScopes(ctx context.Context, roleID string, scopesInput []interfaces.RoleScopeInput) (*interfaces.RoleDetail, error) {
	if scopesInput == nil {
		return nil, apperrors.NewBadRequestError("scopes are required")
	}
	return s.UpdateRole(ctx, roleID, interfaces.UpdateRoleRequest{Scopes: scopesInput})
}

func (s *iamService) PreviewRoleImpact(ctx context.Context, roleID string) (*interfaces.RoleImpactPreview, error) {
	actor, err := s.resolveActor(ctx)
	if err != nil {
		return nil, err
	}
	roleID = strings.TrimSpace(roleID)
	if !actor.Can(policy.IAMRoleRead) || !actor.CanManageResource("role", roleID) {
		return nil, apperrors.NewForbiddenError("permission denied")
	}
	var role types.Role
	if err := s.db.WithContext(ctx).Where("id = ?", roleID).First(&role).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NewNotFoundError("role not found")
		}
		return nil, err
	}
	out := &interfaces.RoleImpactPreview{RoleID: roleID}
	_ = s.db.WithContext(ctx).Model(&types.UserRole{}).Where("role_id = ? AND revoked_at IS NULL", roleID).Count(&out.AffectedUsers).Error
	_ = s.db.WithContext(ctx).Model(&types.ServiceAccountRole{}).Where("role_id = ? AND revoked_at IS NULL", roleID).Count(&out.AffectedServiceAccount).Error
	_ = s.db.WithContext(ctx).Model(&types.KBRoleGrant{}).Where("role_id = ?", roleID).Count(&out.AffectedKnowledgeBases).Error
	_ = s.db.WithContext(ctx).Raw(`
		SELECT COUNT(DISTINCT ak.id)
		FROM api_keys ak
		JOIN api_key_roles akr ON akr.api_key_id = ak.id
		LEFT JOIN user_roles ur ON ur.id = akr.user_role_id AND ur.revoked_at IS NULL
		LEFT JOIN service_account_roles sar ON sar.id = akr.service_account_role_id AND sar.revoked_at IS NULL
		WHERE ak.revoked_at IS NULL AND (ur.role_id = ? OR sar.role_id = ?)
	`, roleID, roleID).Scan(&out.AffectedAPIKeys).Error
	_ = s.db.WithContext(ctx).Raw(`
		SELECT COUNT(DISTINCT me.id)
		FROM mcp_endpoints me
		JOIN mcp_endpoint_roles mer ON mer.endpoint_id = me.id
		JOIN user_roles ur ON ur.id = mer.user_role_id AND ur.revoked_at IS NULL
		WHERE me.deleted_at IS NULL AND ur.role_id = ?
	`, roleID).Scan(&out.AffectedMCPEndpoints).Error
	return out, nil
}

func (s *iamService) ListUserRoles(ctx context.Context, userID string, includeRevoked bool) ([]interfaces.UserRoleView, error) {
	actor, err := s.resolveActor(ctx)
	if err != nil {
		return nil, err
	}
	userID = strings.TrimSpace(userID)
	if !actor.Can(policy.IAMRoleAssignmentRead) || !actor.CanManageResource("user", userID) {
		return nil, apperrors.NewForbiddenError("permission denied")
	}
	return s.queryUserRoles(ctx, userID, includeRevoked)
}

func (s *iamService) ListMyRoles(ctx context.Context) ([]interfaces.UserRoleView, error) {
	caller := types.CallerFromContext(ctx)
	if caller.UserID == "" {
		return nil, apperrors.NewUnauthorizedError("unauthorized")
	}
	return s.queryUserRoles(ctx, caller.UserID, false)
}

func (s *iamService) queryUserRoles(ctx context.Context, userID string, includeRevoked bool) ([]interfaces.UserRoleView, error) {
	q := `
		SELECT ur.id, ur.user_id, ur.role_id, ur.starts_at, ur.expires_at, ur.granted_by,
		       ur.revoked_at, ur.revoked_by, ur.revision, ur.created_at,
		       r.code AS role_code, r.name AS role_name, r.kind AS role_kind,
		       r.status AS role_status, r.assignable_to_key AS assignable_to_key,
		       u.username AS username, u.email AS email
		FROM user_roles ur
		JOIN roles r ON r.id = ur.role_id AND r.deleted_at IS NULL
		JOIN users u ON u.id = ur.user_id
		WHERE ur.user_id = ?` + func() string {
		if includeRevoked {
			return ""
		}
		return " AND ur.revoked_at IS NULL"
	}() + ` ORDER BY ur.created_at DESC`
	var rows []interfaces.UserRoleView
	if err := s.db.WithContext(ctx).Raw(q, userID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *iamService) GrantUserRole(ctx context.Context, userID string, req interfaces.GrantUserRoleRequest) (*interfaces.UserRoleView, error) {
	actor, err := s.resolveActor(ctx)
	if err != nil {
		return nil, err
	}
	userID = strings.TrimSpace(userID)
	roleID := strings.TrimSpace(req.RoleID)
	if userID == "" || roleID == "" {
		return nil, apperrors.NewBadRequestError("user_id and role_id are required")
	}
	if !actor.Can(policy.IAMRoleAssignmentGrant) || !actor.CanManageResource("user", userID) || !actor.CanManageResource("role", roleID) {
		return nil, apperrors.NewForbiddenError("permission denied")
	}
	if !actor.IsSystemAdmin && actor.IsSelfUser(userID) {
		return nil, apperrors.NewForbiddenError("cannot grant roles to yourself")
	}
	if req.StartsAt != nil && req.ExpiresAt != nil && !req.ExpiresAt.After(*req.StartsAt) {
		return nil, apperrors.NewBadRequestError("expires_at must be after starts_at")
	}

	var targetUser types.User
	if err := s.db.WithContext(ctx).Where("id = ? AND is_active = ?", userID, true).First(&targetUser).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NewNotFoundError("active user not found")
		}
		return nil, err
	}
	if targetUser.IsSystemAdmin && !actor.IsSystemAdmin {
		return nil, apperrors.NewForbiddenError("cannot modify role assignments of a system administrator")
	}

	var role types.Role
	if err := s.db.WithContext(ctx).Where("id = ? AND status = ?", roleID, types.RoleStatusActive).First(&role).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NewNotFoundError("active role not found")
		}
		return nil, err
	}

	if !actor.IsSystemAdmin {
		var rolePerms []types.RolePermission
		if err := s.db.WithContext(ctx).Where("role_id = ?", roleID).Find(&rolePerms).Error; err != nil {
			return nil, err
		}
		for _, p := range rolePerms {
			if !actor.CanDelegate(policy.Action(p.Action)) {
				return nil, apperrors.NewForbiddenError("role contains permission exceeding delegation ceiling: " + p.Action)
			}
		}
		var roleScopes []types.RoleManagementScope
		if err := s.db.WithContext(ctx).Where("role_id = ?", roleID).Find(&roleScopes).Error; err != nil {
			return nil, err
		}
		for _, sc := range roleScopes {
			if sc.ResourceType == "all" && !actor.HasAllScope {
				return nil, apperrors.NewForbiddenError("role contains global management scope exceeding caller authority")
			}
			if sc.ResourceType != "all" && !actor.CanManageResource(sc.ResourceType, sc.ResourceID) {
				return nil, apperrors.NewForbiddenError("role contains management scope exceeding caller authority")
			}
		}
	}

	ur := types.UserRole{
		ID:        uuid.NewString(),
		UserID:    userID,
		RoleID:    roleID,
		StartsAt:  req.StartsAt,
		ExpiresAt: req.ExpiresAt,
		GrantedBy: actor.ActorUserID,
		Revision:  1,
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var activeCnt int64
		if err := tx.Model(&types.UserRole{}).Where("user_id = ? AND role_id = ? AND revoked_at IS NULL", userID, roleID).Count(&activeCnt).Error; err != nil {
			return err
		}
		if activeCnt > 0 {
			return apperrors.NewConflictError("user already has this role assigned")
		}
		return tx.Create(&ur).Error
	})
	if err != nil {
		return nil, err
	}
	s.emitAudit(ctx, actor, types.AuditActionIAMUserRoleGranted, "iam", userID, "user_role", ur.ID, userID, map[string]any{
		"user_id": userID,
		"role_id": roleID,
	})
	return &interfaces.UserRoleView{
		UserRole:        ur,
		RoleCode:        role.Code,
		RoleName:        role.Name,
		RoleKind:        role.Kind,
		RoleStatus:      role.Status,
		AssignableToKey: role.AssignableToKey,
		Username:        targetUser.Username,
		Email:           targetUser.Email,
	}, nil
}

func (s *iamService) RevokeUserRole(ctx context.Context, userID string, userRoleID string) error {
	actor, err := s.resolveActor(ctx)
	if err != nil {
		return err
	}
	userID = strings.TrimSpace(userID)
	userRoleID = strings.TrimSpace(userRoleID)
	if !actor.Can(policy.IAMRoleAssignmentRevoke) || !actor.CanManageResource("user", userID) {
		return apperrors.NewForbiddenError("permission denied")
	}
	var targetUser types.User
	if err := s.db.WithContext(ctx).Where("id = ?", userID).First(&targetUser).Error; err == nil {
		if targetUser.IsSystemAdmin && !actor.IsSystemAdmin {
			return apperrors.NewForbiddenError("cannot modify role assignments of a system administrator")
		}
	}
	var ur types.UserRole
	now := time.Now().UTC()
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ? AND revoked_at IS NULL", userRoleID, userID).
			First(&ur).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NewNotFoundError("active user role assignment not found")
			}
			return err
		}
		if !actor.CanManageResource("role", ur.RoleID) {
			return apperrors.NewForbiddenError("role is outside your management scope")
		}
		if err := detachCredentialRoles(tx, []string{ur.ID}, nil); err != nil {
			return err
		}
		return tx.Model(&ur).Updates(map[string]any{
			"revoked_at": &now,
			"revoked_by": actor.ActorUserID,
			"revision":   ur.Revision + 1,
		}).Error
	})
	if err != nil {
		return err
	}
	s.emitAudit(ctx, actor, types.AuditActionIAMUserRoleRevoked, "iam", userID, "user_role", userRoleID, userID, map[string]any{
		"user_id": userID,
		"role_id": ur.RoleID,
	})
	return nil
}

func (s *iamService) PreviewMyCredentialScope(ctx context.Context, req interfaces.CredentialScopePreviewRequest) (*interfaces.CredentialScopePreview, error) {
	caller := types.CallerFromContext(ctx)
	if caller.UserID == "" {
		return nil, apperrors.NewUnauthorizedError("unauthorized")
	}
	forMCP := strings.EqualFold(strings.TrimSpace(req.CredentialType), "mcp")
	forAPIKey := !forMCP

	roleIDs, err := s.resolveBindableUserRoleIDs(ctx, caller.UserID, req.UserRoleIDs)
	if err != nil {
		return nil, err
	}
	if len(roleIDs) == 0 {
		return &interfaces.CredentialScopePreview{
			AvailableKnowledgeBases: []interfaces.CredentialKBPreview{},
			EffectiveKnowledgeBases: []interfaces.CredentialKBPreview{},
			AvailableActions:        []string{},
			EffectiveActions:        []string{},
			ReadOnlyActions:         []string{},
		}, nil
	}
	return computeCredentialScopePreview(ctx, s.db, roleIDs, req.KnowledgeBaseIDs, req.ActionMode, req.AllowedActions, forAPIKey, forMCP)
}

func (s *iamService) resolveBindableUserRoleIDs(ctx context.Context, userID string, userRoleIDs []string) ([]string, error) {
	clean := normalizeStringList(userRoleIDs)
	if len(clean) == 0 {
		return nil, nil
	}
	type row struct {
		ID        string     `gorm:"column:id"`
		RoleID    string     `gorm:"column:role_id"`
		StartsAt  *time.Time `gorm:"column:starts_at"`
		ExpiresAt *time.Time `gorm:"column:expires_at"`
	}
	var rows []row
	err := s.db.WithContext(ctx).Raw(`
		SELECT ur.id, ur.role_id, ur.starts_at, ur.expires_at
		FROM user_roles ur
		JOIN roles r ON r.id = ur.role_id AND r.status = 'active' AND r.deleted_at IS NULL AND r.assignable_to_key = ?
		WHERE ur.user_id = ? AND ur.revoked_at IS NULL AND ur.id IN ?
	`, true, userID, clean).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	now := time.Now()
	validByURID := make(map[string]string, len(rows))
	for _, r := range rows {
		if r.StartsAt != nil && now.Before(*r.StartsAt) {
			continue
		}
		if r.ExpiresAt != nil && !now.Before(*r.ExpiresAt) {
			continue
		}
		validByURID[r.ID] = r.RoleID
	}
	if len(validByURID) != len(clean) {
		return nil, apperrors.NewForbiddenError("one or more selected role assignments are inactive or not assignable to credentials")
	}
	roleIDs := make([]string, 0, len(validByURID))
	for _, roleID := range validByURID {
		if !slices.Contains(roleIDs, roleID) {
			roleIDs = append(roleIDs, roleID)
		}
	}
	return roleIDs, nil
}

func computeCredentialScopePreview(
	ctx context.Context,
	db *gorm.DB,
	roleIDs []string,
	selectedKBIDs []string,
	actionMode types.CredentialActionMode,
	allowedActions []string,
	forAPIKey bool,
	forMCP bool,
) (*interfaces.CredentialScopePreview, error) {
	var permRows []types.RolePermission
	if err := db.WithContext(ctx).Where("role_id IN ? AND allowed = ?", roleIDs, true).Find(&permRows).Error; err != nil {
		return nil, err
	}
	roleActions := make(map[string][]string, len(roleIDs))
	platformActions := make(map[string]struct{})
	for _, p := range permRows {
		def, ok := policy.LookupAction(policy.Action(p.Action))
		if ok && forAPIKey && def.APIKeyAllowed && policy.IsIAMAction(def.Action) {
			platformActions[p.Action] = struct{}{}
		}
		if !ok || !def.Assignable || def.Resource != policy.KnowledgeBase {
			continue
		}
		if forAPIKey && !def.APIKeyAllowed {
			continue
		}
		if forMCP && !def.MCPAllowed {
			continue
		}
		roleActions[p.RoleID] = append(roleActions[p.RoleID], p.Action)
	}

	type kbGrantRow struct {
		KBID        string     `gorm:"column:kb_id"`
		KBName      string     `gorm:"column:kb_name"`
		RoleID      string     `gorm:"column:role_id"`
		Mode        string     `gorm:"column:mode"`
		Permissions []byte     `gorm:"column:permissions"`
		StartsAt    *time.Time `gorm:"column:starts_at"`
		ExpiresAt   *time.Time `gorm:"column:expires_at"`
	}
	var grantRows []kbGrantRow
	err := db.WithContext(ctx).Raw(`
		SELECT krg.kb_id, kb.name AS kb_name, krg.role_id, krg.mode, krg.permissions, krg.starts_at, krg.expires_at
		FROM kb_role_grants krg
		JOIN knowledge_bases kb ON kb.id = krg.kb_id AND kb.deleted_at IS NULL
		JOIN kb_permissions kp ON kp.kb_id = kb.id AND kp.published = ?
		WHERE krg.role_id IN ?
		ORDER BY kb.name ASC, krg.kb_id ASC
	`, true, roleIDs).Scan(&grantRows).Error
	if err != nil {
		return nil, err
	}
	now := time.Now()
	kbOrder := make([]string, 0)
	kbNames := make(map[string]string)
	kbActionSet := make(map[string]map[string]struct{})
	for _, g := range grantRows {
		if g.StartsAt != nil && now.Before(*g.StartsAt) {
			continue
		}
		if g.ExpiresAt != nil && !now.Before(*g.ExpiresAt) {
			continue
		}
		acts := roleActions[g.RoleID]
		if g.Mode == string(types.GrantModeRestricted) {
			var restricted []string
			_ = json.Unmarshal(g.Permissions, &restricted)
			acts = intersectStringSlice(acts, restricted)
		}
		if len(acts) == 0 {
			continue
		}
		if _, exists := kbActionSet[g.KBID]; !exists {
			kbOrder = append(kbOrder, g.KBID)
			kbNames[g.KBID] = g.KBName
			kbActionSet[g.KBID] = make(map[string]struct{})
		}
		for _, a := range acts {
			kbActionSet[g.KBID][a] = struct{}{}
		}
	}

	selectedKBSet := make(map[string]struct{}, len(selectedKBIDs))
	for _, id := range normalizeStringList(selectedKBIDs) {
		selectedKBSet[id] = struct{}{}
	}
	allowSet := make(map[string]struct{}, len(allowedActions))
	for _, a := range normalizeStringList(allowedActions) {
		allowSet[a] = struct{}{}
	}

	availKBs := make([]interfaces.CredentialKBPreview, 0, len(kbOrder))
	effKBs := make([]interfaces.CredentialKBPreview, 0, len(kbOrder))
	availActionUnion := platformActions
	effActionUnion := make(map[string]struct{})
	for a := range platformActions {
		if actionMode != types.ActionModeRestricted || hasKey(allowSet, a) {
			effActionUnion[a] = struct{}{}
		}
	}
	for _, kbID := range kbOrder {
		rawActs := sortedMapKeys(kbActionSet[kbID])
		effActs := rawActs
		if actionMode == types.ActionModeRestricted {
			effActs = make([]string, 0, len(rawActs))
			for _, a := range rawActs {
				if _, ok := allowSet[a]; ok {
					effActs = append(effActs, a)
				}
			}
		}
		item := interfaces.CredentialKBPreview{
			KBID:             kbID,
			KBName:           kbNames[kbID],
			RoleActions:      rawActs,
			EffectiveActions: effActs,
		}
		availKBs = append(availKBs, item)
		for _, a := range rawActs {
			availActionUnion[a] = struct{}{}
		}
		if len(effActs) > 0 && (len(selectedKBSet) == 0 || hasKey(selectedKBSet, kbID)) {
			effKBs = append(effKBs, item)
			for _, a := range effActs {
				effActionUnion[a] = struct{}{}
			}
		}
	}
	availActions := sortedMapKeys(availActionUnion)
	effActions := sortedMapKeys(effActionUnion)
	readOnlyActions := make([]string, 0, len(availActions))
	for _, a := range availActions {
		if def, ok := policy.LookupAction(policy.Action(a)); ok && def.ReadOnly {
			readOnlyActions = append(readOnlyActions, a)
		}
	}
	return &interfaces.CredentialScopePreview{
		AvailableKnowledgeBases: availKBs,
		EffectiveKnowledgeBases: effKBs,
		AvailableActions:        availActions,
		EffectiveActions:        effActions,
		ReadOnlyActions:         readOnlyActions,
	}, nil
}

func (s *iamService) canAccessKBGrants(ctx context.Context, kbID string, kbAction policy.Action, iamAction policy.Action) (*access.IAMActor, bool, error) {
	actor, err := s.resolveActor(ctx)
	if err != nil {
		return nil, false, err
	}
	if ok, err := access.CheckPolicy(ctx, kbID, kbAction); err == nil && ok {
		return actor, true, nil
	}
	if actor.Can(iamAction) && actor.CanManageResource("knowledge_base", kbID) {
		return actor, false, nil
	}
	return nil, false, apperrors.NewForbiddenError("permission denied")
}

func (s *iamService) ListKBGrants(ctx context.Context, kbID string) (*interfaces.KBGrantsOverview, error) {
	kbID = strings.TrimSpace(kbID)
	if _, _, err := s.canAccessKBGrants(ctx, kbID, policy.MemberView, policy.IAMKBGrantRead); err != nil {
		return nil, err
	}
	var meta struct {
		Visibility string `gorm:"column:visibility"`
		Published  bool   `gorm:"column:published"`
		Revision   int64  `gorm:"column:revision"`
	}
	if err := s.db.WithContext(ctx).Table("kb_permissions").Select("visibility, published, revision").Where("kb_id = ?", kbID).First(&meta).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NewNotFoundError("knowledge base not found")
		}
		return nil, err
	}
	owners, err := s.listKBOwners(ctx, kbID)
	if err != nil {
		return nil, err
	}
	var roleGrants []interfaces.KBRoleGrantView
	if err := s.db.WithContext(ctx).Raw(`
		SELECT krg.id, krg.kb_id, krg.role_id, krg.mode, krg.permissions, krg.starts_at, krg.expires_at,
		       krg.granted_by, krg.revision, krg.created_at, krg.updated_at,
		       r.code AS role_code, r.name AS role_name, r.status AS role_status
		FROM kb_role_grants krg
		JOIN roles r ON r.id = krg.role_id AND r.deleted_at IS NULL
		WHERE krg.kb_id = ?
		ORDER BY krg.created_at DESC
	`, kbID).Scan(&roleGrants).Error; err != nil {
		return nil, err
	}
	if len(roleGrants) > 0 {
		roleIDs := make([]string, 0, len(roleGrants))
		for _, rg := range roleGrants {
			roleIDs = append(roleIDs, rg.RoleID)
		}
		var rps []types.RolePermission
		if err := s.db.WithContext(ctx).Where("role_id IN ? AND allowed = ?", roleIDs, true).Find(&rps).Error; err == nil {
			byRole := make(map[string][]string)
			for _, rp := range rps {
				if policy.IsKBAction(policy.Action(rp.Action)) {
					byRole[rp.RoleID] = append(byRole[rp.RoleID], rp.Action)
				}
			}
			for i := range roleGrants {
				acts := byRole[roleGrants[i].RoleID]
				sort.Strings(acts)
				roleGrants[i].RolePermissions = acts
			}
		}
	}
	var userGrants []interfaces.KBUserGrantView
	if err := s.db.WithContext(ctx).Raw(`
		SELECT kug.id, kug.kb_id, kug.user_id, kug.permissions, kug.reason, kug.starts_at, kug.expires_at,
		       kug.granted_by, kug.revision, kug.created_at, kug.updated_at,
		       u.username AS username, u.email AS email
		FROM kb_user_grants kug
		JOIN users u ON u.id = kug.user_id
		WHERE kug.kb_id = ?
		ORDER BY kug.created_at DESC
	`, kbID).Scan(&userGrants).Error; err != nil {
		return nil, err
	}
	return &interfaces.KBGrantsOverview{
		KBID:       kbID,
		Visibility: meta.Visibility,
		Published:  meta.Published,
		Revision:   meta.Revision,
		Owners:     owners,
		RoleGrants: roleGrants,
		UserGrants: userGrants,
	}, nil
}

func (s *iamService) listKBOwners(ctx context.Context, kbID string) ([]interfaces.KBOwnerView, error) {
	var owners []interfaces.KBOwnerView
	err := s.db.WithContext(ctx).Raw(`
		SELECT o.kb_id, o.user_id, u.username, u.email, o.granted_by, o.created_at
		FROM kb_owners o
		JOIN users u ON u.id = o.user_id
		WHERE o.kb_id = ?
		ORDER BY o.created_at ASC
	`, kbID).Scan(&owners).Error
	return owners, err
}

func (s *iamService) AddKBOwner(ctx context.Context, kbID string, userID string) ([]interfaces.KBOwnerView, error) {
	kbID = strings.TrimSpace(kbID)
	userID = strings.TrimSpace(userID)
	if ok, err := access.CheckPolicy(ctx, kbID, policy.KBOwnerTransfer); err != nil {
		return nil, err
	} else if !ok {
		return nil, apperrors.NewForbiddenError("knowledge base ownership transfer permission required")
	}
	actor, _ := s.resolveActor(ctx)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var kb types.KnowledgeBase
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", kbID).First(&kb).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NewNotFoundError("knowledge base not found")
			}
			return err
		}
		var u types.User
		if err := tx.Where("id = ? AND is_active = ?", userID, true).First(&u).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NewNotFoundError("active user not found")
			}
			return err
		}
		owner := types.KBOwner{KBID: kbID, UserID: userID, GrantedBy: types.CallerFromContext(ctx).UserID}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&owner).Error; err != nil {
			return err
		}
		return tx.Exec(`UPDATE kb_permissions SET revision = revision + 1, updated_at = CURRENT_TIMESTAMP WHERE kb_id = ?`, kbID).Error
	})
	if err != nil {
		return nil, err
	}
	s.emitAudit(ctx, actor, types.AuditActionIAMKBOwnerAdded, "knowledge_base", kbID, "kb_owner", userID, userID, map[string]any{"kb_id": kbID, "user_id": userID})
	return s.listKBOwners(ctx, kbID)
}

func (s *iamService) RemoveKBOwner(ctx context.Context, kbID string, userID string) ([]interfaces.KBOwnerView, error) {
	kbID = strings.TrimSpace(kbID)
	userID = strings.TrimSpace(userID)
	if ok, err := access.CheckPolicy(ctx, kbID, policy.KBOwnerTransfer); err != nil {
		return nil, err
	} else if !ok {
		return nil, apperrors.NewForbiddenError("knowledge base ownership transfer permission required")
	}
	actor, _ := s.resolveActor(ctx)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var kb types.KnowledgeBase
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", kbID).First(&kb).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NewNotFoundError("knowledge base not found")
			}
			return err
		}
		var remaining int64
		if err := tx.Raw(`
			SELECT COUNT(1) FROM kb_owners o
			JOIN users u ON u.id = o.user_id AND u.is_active = ? AND u.deleted_at IS NULL
			WHERE o.kb_id = ? AND o.user_id <> ?
		`, true, kbID, userID).Scan(&remaining).Error; err != nil {
			return err
		}
		if remaining == 0 {
			return apperrors.NewConflictError("cannot remove the last active owner of a knowledge base")
		}
		if err := tx.Where("kb_id = ? AND user_id = ?", kbID, userID).Delete(&types.KBOwner{}).Error; err != nil {
			return err
		}
		return tx.Exec(`UPDATE kb_permissions SET revision = revision + 1, updated_at = CURRENT_TIMESTAMP WHERE kb_id = ?`, kbID).Error
	})
	if err != nil {
		return nil, err
	}
	s.emitAudit(ctx, actor, types.AuditActionIAMKBOwnerRemoved, "knowledge_base", kbID, "kb_owner", userID, userID, map[string]any{"kb_id": kbID, "user_id": userID})
	return s.listKBOwners(ctx, kbID)
}

func (s *iamService) UpsertKBRoleGrant(ctx context.Context, kbID string, req interfaces.UpsertKBRoleGrantRequest) (*interfaces.KBRoleGrantView, error) {
	kbID = strings.TrimSpace(kbID)
	roleID := strings.TrimSpace(req.RoleID)
	if kbID == "" || roleID == "" {
		return nil, apperrors.NewBadRequestError("kb_id and role_id are required")
	}
	actor, viaKBManage, err := s.canAccessKBGrants(ctx, kbID, policy.MemberManage, policy.IAMKBGrantRole)
	if err != nil {
		return nil, err
	}
	if req.StartsAt != nil && req.ExpiresAt != nil && !req.ExpiresAt.After(*req.StartsAt) {
		return nil, apperrors.NewBadRequestError("expires_at must be after starts_at")
	}
	var role types.Role
	if err := s.db.WithContext(ctx).Where("id = ? AND status = ?", roleID, types.RoleStatusActive).First(&role).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NewNotFoundError("active role not found")
		}
		return nil, err
	}
	var rolePermRows []types.RolePermission
	if err := s.db.WithContext(ctx).Where("role_id = ? AND allowed = ?", roleID, true).Find(&rolePermRows).Error; err != nil {
		return nil, err
	}
	roleKBActions := make([]string, 0, len(rolePermRows))
	for _, rp := range rolePermRows {
		if policy.IsKBAction(policy.Action(rp.Action)) {
			roleKBActions = append(roleKBActions, rp.Action)
		}
	}
	var storedPerms types.StringArray
	effectiveActions := roleKBActions
	switch req.Mode {
	case types.GrantModeInherit:
		storedPerms = nil
	case types.GrantModeRestricted:
		clean := normalizeStringList(req.Permissions)
		if len(clean) == 0 {
			return nil, apperrors.NewBadRequestError("restricted mode requires at least one permission")
		}
		for _, a := range clean {
			if policy.IsForbiddenSystemAction(a) {
				return nil, apperrors.NewForbiddenError("forbidden action: " + a)
			}
			def, ok := policy.LookupAction(policy.Action(a))
			if !ok || def.Resource != policy.KnowledgeBase || !def.Assignable {
				return nil, apperrors.NewBadRequestError("invalid knowledge base action: " + a)
			}
			if !slices.Contains(roleKBActions, a) {
				return nil, apperrors.NewBadRequestError("restricted permission must be a subset of the role permissions: " + a)
			}
		}
		storedPerms = types.StringArray(clean)
		effectiveActions = clean
	default:
		return nil, apperrors.NewBadRequestError("mode must be inherit or restricted")
	}
	if !viaKBManage && !actor.IsSystemAdmin {
		for _, a := range effectiveActions {
			if !actor.CanDelegate(policy.Action(a)) {
				return nil, apperrors.NewForbiddenError("action exceeds delegation ceiling: " + a)
			}
		}
	}

	var grant types.KBRoleGrant
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var kb types.KnowledgeBase
		if err := tx.Select("id").Where("id = ?", kbID).First(&kb).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NewNotFoundError("knowledge base not found")
			}
			return err
		}
		var existing types.KBRoleGrant
		err := tx.Where("kb_id = ? AND role_id = ?", kbID, roleID).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			grant = types.KBRoleGrant{
				ID:          uuid.NewString(),
				KBID:        kbID,
				RoleID:      roleID,
				Mode:        req.Mode,
				Permissions: storedPerms,
				StartsAt:    req.StartsAt,
				ExpiresAt:   req.ExpiresAt,
				GrantedBy:   actor.ActorUserID,
				Revision:    1,
			}
			// StringArray serializes nil as an empty JSON array. Inherited grants require SQL NULL.
			insert := tx
			if req.Mode == types.GrantModeInherit {
				insert = tx.Omit("Permissions")
			}
			if err := insert.Create(&grant).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			grant = existing
			grant.Mode = req.Mode
			grant.Permissions = storedPerms
			grant.StartsAt = req.StartsAt
			grant.ExpiresAt = req.ExpiresAt
			grant.GrantedBy = actor.ActorUserID
			grant.Revision++
			updates := map[string]any{
				"mode":       grant.Mode,
				"starts_at":  grant.StartsAt,
				"expires_at": grant.ExpiresAt,
				"granted_by": grant.GrantedBy,
				"revision":   grant.Revision,
				"updated_at": time.Now().UTC(),
			}
			if req.Mode == types.GrantModeInherit {
				updates["permissions"] = nil
			} else {
				updates["permissions"] = grant.Permissions
			}
			if err := tx.Model(&grant).Updates(updates).Error; err != nil {
				return err
			}
		}
		return tx.Exec(`UPDATE kb_permissions SET revision = revision + 1, updated_at = CURRENT_TIMESTAMP WHERE kb_id = ?`, kbID).Error
	})
	if err != nil {
		return nil, err
	}
	s.emitAudit(ctx, actor, types.AuditActionIAMKBRoleGrantUpserted, "knowledge_base", kbID, "kb_role_grant", grant.ID, "", map[string]any{
		"kb_id":   kbID,
		"role_id": roleID,
		"mode":    req.Mode,
	})
	sort.Strings(roleKBActions)
	return &interfaces.KBRoleGrantView{
		KBRoleGrant:     grant,
		RoleCode:        role.Code,
		RoleName:        role.Name,
		RoleStatus:      role.Status,
		RolePermissions: roleKBActions,
	}, nil
}

func (s *iamService) RevokeKBRoleGrant(ctx context.Context, kbID string, roleID string) error {
	kbID = strings.TrimSpace(kbID)
	roleID = strings.TrimSpace(roleID)
	actor, _, err := s.canAccessKBGrants(ctx, kbID, policy.MemberManage, policy.IAMKBGrantRevoke)
	if err != nil {
		return err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Where("kb_id = ? AND role_id = ?", kbID, roleID).Delete(&types.KBRoleGrant{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return apperrors.NewNotFoundError("knowledge base role grant not found")
		}
		return tx.Exec(`UPDATE kb_permissions SET revision = revision + 1, updated_at = CURRENT_TIMESTAMP WHERE kb_id = ?`, kbID).Error
	})
	if err != nil {
		return err
	}
	s.emitAudit(ctx, actor, types.AuditActionIAMKBRoleGrantRevoked, "knowledge_base", kbID, "kb_role_grant", roleID, "", map[string]any{
		"kb_id":   kbID,
		"role_id": roleID,
	})
	return nil
}

func (s *iamService) UpsertKBUserGrant(ctx context.Context, kbID string, req interfaces.UpsertKBUserGrantRequest) (*interfaces.KBUserGrantView, error) {
	kbID = strings.TrimSpace(kbID)
	userID := strings.TrimSpace(req.UserID)
	if kbID == "" || userID == "" {
		return nil, apperrors.NewBadRequestError("kb_id and user_id are required")
	}
	actor, viaKBManage, err := s.canAccessKBGrants(ctx, kbID, policy.MemberManage, policy.IAMKBGrantUser)
	if err != nil {
		return nil, err
	}
	if req.StartsAt != nil && req.ExpiresAt != nil && !req.ExpiresAt.After(*req.StartsAt) {
		return nil, apperrors.NewBadRequestError("expires_at must be after starts_at")
	}
	cleanPerms := normalizeStringList(req.Permissions)
	if len(cleanPerms) == 0 {
		return nil, apperrors.NewBadRequestError("at least one permission is required")
	}
	for _, a := range cleanPerms {
		if policy.IsForbiddenSystemAction(a) {
			return nil, apperrors.NewForbiddenError("forbidden action: " + a)
		}
		def, ok := policy.LookupAction(policy.Action(a))
		if !ok || def.Resource != policy.KnowledgeBase || !def.Assignable {
			return nil, apperrors.NewBadRequestError("invalid knowledge base action: " + a)
		}
		if !viaKBManage && !actor.IsSystemAdmin && !actor.CanDelegate(policy.Action(a)) {
			return nil, apperrors.NewForbiddenError("action exceeds delegation ceiling: " + a)
		}
	}
	var targetUser types.User
	if err := s.db.WithContext(ctx).Where("id = ? AND is_active = ?", userID, true).First(&targetUser).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apperrors.NewNotFoundError("active user not found")
		}
		return nil, err
	}

	var grant types.KBUserGrant
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var kb types.KnowledgeBase
		if err := tx.Select("id").Where("id = ?", kbID).First(&kb).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperrors.NewNotFoundError("knowledge base not found")
			}
			return err
		}
		var existing types.KBUserGrant
		err := tx.Where("kb_id = ? AND user_id = ?", kbID, userID).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			grant = types.KBUserGrant{
				ID:          uuid.NewString(),
				KBID:        kbID,
				UserID:      userID,
				Permissions: types.StringArray(cleanPerms),
				Reason:      strings.TrimSpace(req.Reason),
				StartsAt:    req.StartsAt,
				ExpiresAt:   req.ExpiresAt,
				GrantedBy:   actor.ActorUserID,
				Revision:    1,
			}
			if err := tx.Create(&grant).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			grant = existing
			grant.Permissions = types.StringArray(cleanPerms)
			grant.Reason = strings.TrimSpace(req.Reason)
			grant.StartsAt = req.StartsAt
			grant.ExpiresAt = req.ExpiresAt
			grant.GrantedBy = actor.ActorUserID
			grant.Revision++
			if err := tx.Model(&grant).Updates(map[string]any{
				"permissions": grant.Permissions,
				"reason":      grant.Reason,
				"starts_at":   grant.StartsAt,
				"expires_at":  grant.ExpiresAt,
				"granted_by":  grant.GrantedBy,
				"revision":    grant.Revision,
				"updated_at":  time.Now().UTC(),
			}).Error; err != nil {
				return err
			}
		}
		return tx.Exec(`UPDATE kb_permissions SET revision = revision + 1, updated_at = CURRENT_TIMESTAMP WHERE kb_id = ?`, kbID).Error
	})
	if err != nil {
		return nil, err
	}
	s.emitAudit(ctx, actor, types.AuditActionIAMKBUserGrantUpserted, "knowledge_base", kbID, "kb_user_grant", grant.ID, userID, map[string]any{
		"kb_id":       kbID,
		"user_id":     userID,
		"permissions": cleanPerms,
	})
	return &interfaces.KBUserGrantView{
		KBUserGrant: grant,
		Username:    targetUser.Username,
		Email:       targetUser.Email,
	}, nil
}

func (s *iamService) RevokeKBUserGrant(ctx context.Context, kbID string, userID string) error {
	kbID = strings.TrimSpace(kbID)
	userID = strings.TrimSpace(userID)
	actor, _, err := s.canAccessKBGrants(ctx, kbID, policy.MemberManage, policy.IAMKBGrantRevoke)
	if err != nil {
		return err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Where("kb_id = ? AND user_id = ?", kbID, userID).Delete(&types.KBUserGrant{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return apperrors.NewNotFoundError("knowledge base user grant not found")
		}
		return tx.Exec(`UPDATE kb_permissions SET revision = revision + 1, updated_at = CURRENT_TIMESTAMP WHERE kb_id = ?`, kbID).Error
	})
	if err != nil {
		return err
	}
	s.emitAudit(ctx, actor, types.AuditActionIAMKBUserGrantRevoked, "knowledge_base", kbID, "kb_user_grant", userID, userID, map[string]any{
		"kb_id":   kbID,
		"user_id": userID,
	})
	return nil
}

func normalizeStringList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, item := range in {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, dup := seen[item]; dup {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

func intersectStringSlice(base, allowed []string) []string {
	set := make(map[string]struct{}, len(allowed))
	for _, a := range allowed {
		set[strings.TrimSpace(a)] = struct{}{}
	}
	out := make([]string, 0, len(base))
	for _, a := range base {
		if _, ok := set[a]; ok {
			out = append(out, a)
		}
	}
	return out
}

func sortedMapKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func hasKey(m map[string]struct{}, k string) bool {
	_, ok := m[k]
	return ok
}

// A credential with no remaining assignments must be explicitly rebound before reuse.
func detachCredentialRoles(tx *gorm.DB, users, services any) error {
	var keys []types.APIKeyRole
	var endpoints []types.MCPEndpointRole
	if users != nil {
		if err := tx.Clauses(clause.Returning{}).Where("user_role_id IN (?)", users).Delete(&endpoints).Error; err != nil {
			return err
		}
		if len(endpoints) > 0 {
			ids := make([]string, 0, len(endpoints))
			for _, e := range endpoints {
				ids = append(ids, e.EndpointID)
			}
			if err := tx.Model(&types.MCPEndpoint{}).Where("id IN ? AND authorization_status = ? AND NOT EXISTS (SELECT 1 FROM mcp_endpoint_roles WHERE endpoint_id = mcp_endpoints.id)", ids, types.CredentialRoleBound).Update("authorization_status", types.CredentialPendingAssignment).Error; err != nil {
				return err
			}
		}
	}
	q := tx.Clauses(clause.Returning{})
	if users != nil {
		q = q.Where("user_role_id IN (?)", users)
	}
	if services != nil {
		q = q.Or("service_account_role_id IN (?)", services)
	}
	if err := q.Delete(&keys).Error; err != nil {
		return err
	}
	if len(keys) == 0 {
		return nil
	}
	ids := make([]uint64, 0, len(keys))
	for _, k := range keys {
		ids = append(ids, k.APIKeyID)
	}
	return tx.Model(&types.APIKey{}).Where("id IN ? AND authorization_status = ? AND NOT EXISTS (SELECT 1 FROM api_key_roles WHERE api_key_id = api_keys.id)", ids, types.CredentialRoleBound).Update("authorization_status", types.CredentialPendingAssignment).Error
}
