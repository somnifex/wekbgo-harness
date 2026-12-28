package access

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/somnifex/wekbgo/internal/application/access/policy"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
)

type policyKey struct{}
type actionKey struct{}

// WithPolicyAction 仅改变当前子操作，共享本次请求加载的配置。
func WithPolicyAction(ctx context.Context, action policy.Action) context.Context {
	return context.WithValue(ctx, actionKey{}, action)
}

// authenticatedRequest 区分经过认证中间件的请求与已经准入的内部任务。
func authenticatedRequest(ctx context.Context) bool {
	_, principal := ctx.Value(types.PrincipalContextKey).(types.Principal)
	return principal || types.PrincipalAuthSourceFromContext(ctx) != ""
}

// PrimePolicies 批量加载列表。缺失或无效的配置不得进入授权缓存。
func PrimePolicies(ctx context.Context, kbs []*types.KnowledgeBase) error {
	p, _ := ctx.Value(policyKey{}).(*requestPolicy)
	if len(kbs) == 0 || (p == nil && !authenticatedRequest(ctx)) {
		return nil
	}
	if p == nil || p.store.DB == nil {
		return ErrForbidden
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	ids := make([]string, 0, len(kbs))
	for _, kb := range kbs {
		ids = append(ids, kb.ID)
	}
	metas, err := loadKBPolicyMetas(p.store.DB.WithContext(ctx), ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		m, ok := metas[id]
		if !ok {
			return fmt.Errorf("知识库 %s 的权限配置缺失", id)
		}
		p.metas[id] = m
	}
	return nil
}

// MutationOwner 将已通过动作校验的调用者映射到写入检查。
func MutationOwner(ctx context.Context, kb *types.KnowledgeBase) (string, error) {
	active, allowed, err := EnforcedAction(ctx, kb, "")
	if err != nil {
		return "", err
	}
	if !active {
		return "", ErrForbidden
	}
	if allowed {
		return types.CallerFromContext(ctx).UserID, nil
	}
	return "", nil
}

// KnowledgeResponse 隐去原件位置和手工稿正文。编辑器需要手工稿正文，预览通过独立接口读取。
func KnowledgeResponse(ctx context.Context, k *types.Knowledge) *types.Knowledge {
	if k == nil {
		return nil
	}
	p, _ := ctx.Value(policyKey{}).(*requestPolicy)
	out := *k
	out.FilePath = ""
	out.Metadata = k.PublicMetadata()
	if k.Type == "manual" {
		canEdit := false
		if p != nil {
			allowed, err := CheckPolicy(ctx, k.KnowledgeBaseID, policy.ContentEdit)
			canEdit = err == nil && allowed
		}
		if !canEdit {
			var data map[string]json.RawMessage
			if json.Unmarshal(out.Metadata, &data) == nil {
				delete(data, "content")
				out.Metadata, _ = json.Marshal(data)
			} else {
				out.Metadata = nil
			}
		}
	}
	return &out
}

func KnowledgeResponses(ctx context.Context, rows []*types.Knowledge) []*types.Knowledge {
	if rows == nil {
		return nil
	}
	result := make([]*types.Knowledge, len(rows))
	for i, k := range rows {
		result[i] = KnowledgeResponse(ctx, k)
	}
	return result
}

func PermissionView(ctx context.Context, kb *types.KnowledgeBase) map[string]any {
	p, _ := ctx.Value(policyKey{}).(*requestPolicy)
	if p == nil {
		return nil
	}
	snap, err := p.snapshot(ctx, kb.ID)
	if err != nil {
		return nil
	}
	allowed := []policy.Action{}
	for _, a := range policy.AllKBActions() {
		if d, e := p.evaluateWithSnapshot(ctx, snap, a); e == nil && d.Allowed {
			allowed = append(allowed, a)
		}
	}
	return map[string]any{
		"directly_granted": snap.directGrant,
		"is_owner":         snap.isOwner,
		"allowed_actions":  allowed,
		"visibility":       snap.meta.Visibility,
		"published":        snap.meta.Published,
	}
}

type requestPolicy struct {
	store     PermissionStore
	action    policy.Action
	mu        sync.Mutex
	metas     map[string]KBPolicyMeta
	snapshots map[string]kbSnapshot
}

// WithPolicy 只在当前请求中复用加载结果。授权主体始终取自原始认证上下文。
func WithPolicy(ctx context.Context, store PermissionStore, action policy.Action) context.Context {
	return context.WithValue(ctx, policyKey{}, &requestPolicy{
		store:     store,
		action:    action,
		metas:     make(map[string]KBPolicyMeta),
		snapshots: make(map[string]kbSnapshot),
	})
}

func (p *requestPolicy) loadMeta(ctx context.Context, id string) (KBPolicyMeta, error) {
	if p.store.DB == nil {
		return KBPolicyMeta{}, ErrForbidden
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if m, ok := p.metas[id]; ok {
		return m, nil
	}
	m, err := loadKBPolicyMeta(p.store.DB.WithContext(ctx), id)
	if err == nil {
		p.metas[id] = m
	}
	return m, err
}

func snapshotCacheKey(ctx context.Context, kbID string) string {
	principal, _ := types.PrincipalFromContext(ctx)
	caller := types.CallerFromContext(ctx)
	scope, hasKey := types.APIKeyScopeFromContext(ctx)
	admin := types.IsSystemAdminFromContext(ctx)
	authSrc := types.PrincipalAuthSourceFromContext(ctx)
	return fmt.Sprintf("%s|%s:%s:%s|u=%s|k=%v:%d:%s|adm=%v|src=%s",
		kbID, principal.Type, principal.ID, principal.ActingVia, caller.UserID, hasKey, scope.KeyID, scope.HolderType, admin, authSrc)
}

func (p *requestPolicy) snapshot(ctx context.Context, id string) (kbSnapshot, error) {
	if id == "" {
		return kbSnapshot{}, errors.New("empty knowledge base id")
	}
	key := snapshotCacheKey(ctx, id)
	p.mu.Lock()
	if snap, ok := p.snapshots[key]; ok {
		p.mu.Unlock()
		return snap, nil
	}
	p.mu.Unlock()

	meta, err := p.loadMeta(ctx, id)
	if err != nil {
		return kbSnapshot{}, err
	}
	snap, err := resolveSnapshotForContext(ctx, p.store.DB.WithContext(ctx), p.store, meta)
	if err != nil {
		return kbSnapshot{}, err
	}
	p.mu.Lock()
	p.snapshots[key] = snap
	p.mu.Unlock()
	return snap, nil
}

type grants []policy.Grant

func (g grants) Grants(context.Context, policy.Subject, policy.Resource) ([]policy.Grant, error) {
	return g, nil
}

func resolveSnapshotForContext(ctx context.Context, db *gorm.DB, store PermissionStore, meta KBPolicyMeta) (kbSnapshot, error) {
	caller := types.CallerFromContext(ctx)
	principal, _ := types.PrincipalFromContext(ctx)
	scope, hasKey := types.APIKeyScopeFromContext(ctx)
	if hasKey {
		if ep, ok := ctx.Value(types.MCPEndpointContextKey).(*types.MCPEndpoint); ok && ep != nil && principal.Type == types.PrincipalMCPEndpoint {
			return resolveMCPEndpointKBGrants(db, meta, ep)
		}
		return resolveAPIKeyKBGrants(db, meta, scope)
	}
	if principal.Type != types.PrincipalWebUser || principal.ID != caller.UserID || caller.UserID == "" {
		return kbSnapshot{meta: meta}, nil
	}
	authSrc := types.PrincipalAuthSourceFromContext(ctx)
	isSysAdmin := types.IsSystemAdminFromContext(ctx) && (authSrc == types.AuthSourceWeb || authSrc == "")
	return resolveUserKBGrants(ctx, db, store, meta, caller.UserID, isSysAdmin)
}

func (p *requestPolicy) evaluateWithSnapshot(ctx context.Context, snap kbSnapshot, action policy.Action) (policy.Decision, error) {
	return p.evaluateAt(ctx, snap, action, time.Time{})
}

func (p *requestPolicy) evaluateAt(ctx context.Context, snap kbSnapshot, action policy.Action, now time.Time) (policy.Decision, error) {
	caller := types.CallerFromContext(ctx)
	actor := policy.Actor{Subject: policy.Subject{Kind: policy.User, ID: caller.UserID}, Active: true}
	r := policy.Resource{Kind: policy.KnowledgeBase, ID: snap.meta.KBID, State: policy.Active, Published: snap.meta.Published}
	principal, _ := types.PrincipalFromContext(ctx)
	scope, key := types.APIKeyScopeFromContext(ctx)
	switch {
	case key:
		actor.Kind, actor.ID = policy.APIKey, strconv.FormatUint(scope.KeyID, 10)
		if ep, ok := ctx.Value(types.MCPEndpointContextKey).(*types.MCPEndpoint); ok && ep != nil && principal.Type == types.PrincipalMCPEndpoint {
			actor.Kind, actor.ID = policy.Application, ep.ID
			actor.Active = ep.Enabled && ep.ID != "" && (ep.ExpiresAt == nil || ep.ExpiresAt.After(time.Now()))
			if !ep.AllowsKnowledgeBase(snap.meta.KBID) {
				actor.Active = false
			}
		} else if scope.KeyID == 0 || scope.IsPlatform() || principal.Type != types.PrincipalApplication {
			actor.Active = false
		}
		if !scope.AllowsKnowledgeBase(snap.meta.KBID) {
			actor.Active = false
		}
	case principal.Type != types.PrincipalWebUser || principal.ID != caller.UserID:
		actor.Active = false
	}
	decision, err := policy.Evaluate(ctx, grants(snap.grants), policy.Request{Actor: actor, Resource: r, Action: action}, now)
	if err != nil || !decision.Allowed || !key || principal.ActingVia == "" {
		return decision, err
	}
	if caller.UserID == "" || principal.ActingVia != "user:"+caller.UserID || types.PrincipalAuthSourceFromContext(ctx) != types.AuthSourceAPISignedToken {
		return policy.Decision{}, ErrForbidden
	}
	// Require a second independent decision for the mapped active account without system admin inheritance.
	userCtx := context.WithValue(ctx, types.APIKeyScopeContextKey, nil)
	userCtx = context.WithValue(userCtx, types.SystemAdminContextKey, false)
	userCtx = types.WithPrincipal(userCtx, types.Principal{Type: types.PrincipalWebUser, ID: caller.UserID})
	userSnap, err := p.snapshot(userCtx, snap.meta.KBID)
	if err != nil {
		return policy.Decision{}, err
	}
	return p.evaluateAt(userCtx, userSnap, action, now)
}

// CheckPolicy 按本次请求的主体和目标库动作判定。
func CheckPolicy(ctx context.Context, id string, action policy.Action) (bool, error) {
	p, _ := ctx.Value(policyKey{}).(*requestPolicy)
	if p == nil {
		if authenticatedRequest(ctx) {
			return false, ErrForbidden
		}
		return taskAllows(ctx, id, action), nil
	}
	snap, err := p.snapshot(ctx, id)
	if err != nil {
		return false, err
	}
	if action == "" {
		action, _ = ctx.Value(actionKey{}).(policy.Action)
		if action == "" {
			action = p.action
		}
	}
	if action == "" {
		action = policy.KBView
	}
	d, err := p.evaluateWithSnapshot(ctx, snap, action)
	if err != nil {
		return false, err
	}
	if !d.Allowed {
		logger.Infof(ctx, "[kb-policy] kb=%s revision=%d action=%s reason=%s actor=%q", id, snap.meta.Revision, action, d.Reason, types.CallerFromContext(ctx).UserID)
	}
	return d.Allowed, nil
}

// EnforcedAction 仅供已解析到真实库的路由及界面使用。
func EnforcedAction(ctx context.Context, kb *types.KnowledgeBase, action policy.Action) (bool, bool, error) {
	p, _ := ctx.Value(policyKey{}).(*requestPolicy)
	if p == nil && !authenticatedRequest(ctx) {
		return false, false, nil
	}
	allowed, err := CheckPolicy(ctx, kb.ID, action)
	return true, allowed, err
}

// AllowStoredFile 检查调用者对文件关联的全部知识库的下载权限。
func AllowStoredFile(ctx context.Context, path string) bool {
	return checkFileParents(ctx, path, false)
}

// HasActiveFileBinding 仅供路由在验证短链或签名后复核实际绑定，不能用于签发授权。
func HasActiveFileBinding(ctx context.Context, path string) bool {
	return checkFileParents(ctx, path, true)
}

func checkFileParents(ctx context.Context, path string, verifiedLink bool) bool {
	p, _ := ctx.Value(policyKey{}).(*requestPolicy)
	backendID, physical, scoped := types.ParseStorageBackendPath(path)
	if p == nil || p.store.DB == nil || !scoped || types.ParseProviderScheme(physical) == "" {
		return false
	}
	var ids []string
	err := p.store.DB.WithContext(ctx).Raw(`WITH matched AS (
 SELECT id, handle FROM resources
 WHERE storage_backend_id=? AND physical_path IN (?,?) AND deleted_at IS NULL AND state='active' AND (expires_at IS NULL OR expires_at>CURRENT_TIMESTAMP)
)
 SELECT k.knowledge_base_id FROM knowledges k WHERE k.deleted_at IS NULL AND k.file_path=?
 UNION SELECT k.knowledge_base_id FROM matched r JOIN resource_bindings b ON b.resource_id=r.id
 JOIN knowledges k ON b.owner_type='knowledge' AND b.owner_id=k.id AND k.deleted_at IS NULL
 UNION SELECT k.knowledge_base_id FROM matched r JOIN knowledges k ON k.deleted_at IS NULL AND k.file_path=('resource://' || r.handle)`,
		backendID, physical, path, path).Scan(&ids).Error
	if err != nil || len(ids) == 0 {
		return false
	}
	// 签名和短链已由路由验证。仍须确认存在有效的父库和文档绑定。
	if verifiedLink {
		var count int64
		return p.store.DB.WithContext(ctx).Model(&types.KnowledgeBase{}).Where("id IN ?", ids).Count(&count).Error == nil && count == int64(len(ids))
	}
	for _, id := range ids {
		if ok, err := CheckPolicy(ctx, id, policy.AssetDownload); err != nil || !ok {
			return false
		}
	}
	return true
}
