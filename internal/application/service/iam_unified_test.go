package service

import (
	"context"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/application/access"
	"github.com/somnifex/wekbgo/internal/application/access/policy"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func setupUnifiedIAMTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	ddls := []string{
		`CREATE TABLE users (id TEXT PRIMARY KEY, username TEXT, email TEXT, is_active BOOLEAN DEFAULT 1, is_system_admin BOOLEAN DEFAULT 0, deleted_at DATETIME)`,
		`CREATE TABLE knowledge_bases (id TEXT PRIMARY KEY, is_temporary BOOLEAN NOT NULL DEFAULT 0, name TEXT, description TEXT, creator_id TEXT, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME)`,
		`CREATE TABLE kb_permissions (kb_id TEXT PRIMARY KEY, revision INTEGER NOT NULL DEFAULT 1, visibility TEXT NOT NULL DEFAULT 'restricted', published BOOLEAN NOT NULL DEFAULT 0, updated_at DATETIME)`,
		`CREATE TABLE kb_owners (kb_id TEXT NOT NULL, user_id TEXT NOT NULL, granted_by TEXT, created_at DATETIME, PRIMARY KEY (kb_id, user_id))`,
		`CREATE TABLE roles (id TEXT PRIMARY KEY, code TEXT NOT NULL, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', kind TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active', assignable_to_key BOOLEAN NOT NULL DEFAULT 0, revision INTEGER NOT NULL DEFAULT 1, created_by TEXT, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME)`,
		`CREATE TABLE role_permissions (role_id TEXT NOT NULL, action TEXT NOT NULL, allowed BOOLEAN NOT NULL DEFAULT 1, delegable BOOLEAN NOT NULL DEFAULT 0, created_at DATETIME, PRIMARY KEY (role_id, action))`,
		`CREATE TABLE role_management_scopes (id TEXT PRIMARY KEY, role_id TEXT NOT NULL, resource_type TEXT NOT NULL, resource_id TEXT NOT NULL, created_by TEXT, created_at DATETIME)`,
		`CREATE TABLE user_roles (id TEXT PRIMARY KEY, user_id TEXT NOT NULL, role_id TEXT NOT NULL, starts_at DATETIME, expires_at DATETIME, granted_by TEXT, revoked_at DATETIME, revoked_by TEXT, revision INTEGER NOT NULL DEFAULT 1, created_at DATETIME)`,
		`CREATE TABLE service_accounts (id TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active', revision INTEGER NOT NULL DEFAULT 1, created_by TEXT, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME)`,
		`CREATE TABLE service_account_roles (id TEXT PRIMARY KEY, service_account_id TEXT NOT NULL, role_id TEXT NOT NULL, granted_by TEXT, revoked_at DATETIME, revoked_by TEXT, created_at DATETIME)`,
		`CREATE TABLE kb_role_grants (id TEXT PRIMARY KEY, kb_id TEXT NOT NULL, role_id TEXT NOT NULL, mode TEXT NOT NULL, permissions TEXT CHECK (mode != 'inherit' OR permissions IS NULL), starts_at DATETIME, expires_at DATETIME, granted_by TEXT, revision INTEGER NOT NULL DEFAULT 1, created_at DATETIME, updated_at DATETIME, UNIQUE(kb_id, role_id))`,
		`CREATE TABLE kb_user_grants (id TEXT PRIMARY KEY, kb_id TEXT NOT NULL, user_id TEXT NOT NULL, permissions TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '', starts_at DATETIME, expires_at DATETIME, granted_by TEXT, revision INTEGER NOT NULL DEFAULT 1, created_at DATETIME, updated_at DATETIME, UNIQUE(kb_id, user_id))`,
		`CREATE TABLE api_keys (id INTEGER PRIMARY KEY AUTOINCREMENT, owner_id TEXT, holder_user_id TEXT, holder_type TEXT NOT NULL DEFAULT 'user', holder_id TEXT, action_mode TEXT NOT NULL DEFAULT 'inherit', allowed_actions TEXT, authorization_status TEXT NOT NULL DEFAULT 'role_bound', scope_type TEXT NOT NULL DEFAULT 'application', name TEXT NOT NULL, key_hash TEXT NOT NULL, api_key TEXT, knowledge_base_ids TEXT, capabilities TEXT, last_used_at DATETIME, expires_at DATETIME, revoked_at DATETIME, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME)`,
		`CREATE TABLE api_key_roles (id TEXT PRIMARY KEY, api_key_id INTEGER NOT NULL, user_role_id TEXT, service_account_role_id TEXT, created_at DATETIME)`,
		`CREATE TABLE mcp_endpoints (id TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT DEFAULT '', enabled BOOLEAN NOT NULL DEFAULT 1, holder_user_id TEXT, action_mode TEXT NOT NULL DEFAULT 'inherit', allowed_actions TEXT, authorization_status TEXT NOT NULL DEFAULT 'role_bound', expires_at DATETIME, token_hash TEXT NOT NULL, token_hint TEXT NOT NULL DEFAULT '', knowledge_base_ids TEXT, tools TEXT NOT NULL DEFAULT '[]', default_agent_id TEXT NOT NULL DEFAULT '', rate_limit_per_minute INTEGER NOT NULL DEFAULT 60, last_used_at DATETIME, created_by TEXT, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME)`,
		`CREATE TABLE mcp_endpoint_roles (endpoint_id TEXT NOT NULL, user_role_id TEXT NOT NULL, created_at DATETIME, PRIMARY KEY (endpoint_id, user_role_id))`,
	}
	for _, ddl := range ddls {
		require.NoError(t, db.Exec(ddl).Error)
	}

	seed := []string{
		`INSERT INTO users (id, username, email, is_active, is_system_admin) VALUES ('admin', 'admin', 'admin@local', 1, 1)`,
		`INSERT INTO users (id, username, email, is_active, is_system_admin) VALUES ('subadmin', 'subadmin', 'sub@local', 1, 0)`,
		`INSERT INTO users (id, username, email, is_active, is_system_admin) VALUES ('alice', 'alice', 'alice@local', 1, 0)`,
		`INSERT INTO users (id, username, email, is_active, is_system_admin) VALUES ('bob', 'bob', 'bob@local', 1, 0)`,
		`INSERT INTO knowledge_bases (id, name, description, creator_id) VALUES ('kb-1', '研发知识库', '', 'admin')`,
		`INSERT INTO knowledge_bases (id, name, description, creator_id) VALUES ('kb-2', '财务知识库', '', 'admin')`,
		`INSERT INTO kb_permissions (kb_id, revision, visibility, published) VALUES ('kb-1', 1, 'restricted', 1)`,
		`INSERT INTO kb_permissions (kb_id, revision, visibility, published) VALUES ('kb-2', 1, 'restricted', 0)`,
		`INSERT INTO kb_owners (kb_id, user_id, granted_by) VALUES ('kb-1', 'admin', 'admin')`,
		`INSERT INTO kb_owners (kb_id, user_id, granted_by) VALUES ('kb-2', 'admin', 'admin')`,
	}
	for _, q := range seed {
		require.NoError(t, db.Exec(q).Error)
	}
	return db
}

func webUserCtx(userID string, isSystemAdmin bool) context.Context {
	ctx := types.WithCaller(context.Background(), types.Caller{UserID: userID})
	ctx = types.WithPrincipal(ctx, types.Principal{Type: types.PrincipalWebUser, ID: userID})
	ctx = types.WithPrincipalAuthSource(ctx, types.AuthSourceWeb)
	ctx = context.WithValue(ctx, types.UserIDContextKey, userID)
	if isSystemAdmin {
		ctx = context.WithValue(ctx, types.SystemAdminContextKey, true)
	}
	return ctx
}

func TestIAMDeleteRoleUsingAssignmentSubqueries(t *testing.T) {
	db := setupUnifiedIAMTestDB(t)
	svc := NewIAMService(db, nil)
	ctx := webUserCtx("admin", true)
	role, err := svc.CreateRole(ctx, interfaces.CreateRoleRequest{Code: "wiki_role", Name: "Wiki", Kind: types.RoleKindBusiness, AssignableToKey: true, Permissions: []interfaces.RolePermissionInput{{Action: string(policy.AssetView), Allowed: true}}})
	require.NoError(t, err)
	assignment, err := svc.GrantUserRole(ctx, "alice", interfaces.GrantUserRoleRequest{RoleID: role.ID})
	require.NoError(t, err)
	require.NoError(t, db.Exec(`INSERT INTO mcp_endpoint_roles (endpoint_id,user_role_id) VALUES ('endpoint',?), ('other','other-role')`, assignment.ID).Error)
	require.NoError(t, svc.DeleteRole(ctx, role.ID))
	var ids []string
	require.NoError(t, db.Table("mcp_endpoint_roles").Pluck("endpoint_id", &ids).Error)
	require.Equal(t, []string{"other"}, ids)
}

func TestIAMDelegationCeilingScopeAndSelfEscalation(t *testing.T) {
	db := setupUnifiedIAMTestDB(t)
	iamSvc := NewIAMService(db, nil)
	adminCtx := webUserCtx("admin", true)

	// 部门管理员仅可转授 kb.view 和 search.execute，用户和知识库范围限于 alice 和 kb-1。
	subIAMRole, err := iamSvc.CreateRole(adminCtx, interfaces.CreateRoleRequest{
		Code:            "dept_iam",
		Name:            "部门权限管理员",
		Kind:            types.RoleKindIAM,
		AssignableToKey: false,
		Permissions: []interfaces.RolePermissionInput{
			{Action: string(policy.IAMRoleRead), Allowed: true, Delegable: false},
			{Action: string(policy.IAMRoleCreate), Allowed: true, Delegable: false},
			{Action: string(policy.IAMRoleAssignmentGrant), Allowed: true, Delegable: false},
			{Action: string(policy.IAMKBGrantRole), Allowed: true, Delegable: false},
			{Action: string(policy.KBView), Allowed: false, Delegable: true},
			{Action: string(policy.SearchExecute), Allowed: false, Delegable: true},
		},
		Scopes: []interfaces.RoleScopeInput{
			{ResourceType: "user", ResourceID: "alice"},
			{ResourceType: "knowledge_base", ResourceID: "kb-1"},
		},
	})
	require.NoError(t, err)

	for _, permission := range subIAMRole.Permissions {
		if permission.Delegable {
			require.False(t, permission.Allowed)
		}
	}
	changed := "should roll back"
	_, err = iamSvc.UpdateRole(adminCtx, subIAMRole.ID, interfaces.UpdateRoleRequest{Name: &changed, Revision: subIAMRole.Revision, Permissions: []interfaces.RolePermissionInput{}, Scopes: []interfaces.RoleScopeInput{{ResourceType: "invalid"}}})
	require.Error(t, err)
	original, err := iamSvc.GetRole(adminCtx, subIAMRole.ID)
	require.NoError(t, err)
	require.Equal(t, subIAMRole.Revision, original.Revision)
	require.Equal(t, subIAMRole.Name, original.Name)
	require.Equal(t, subIAMRole.Permissions, original.Permissions)
	_, err = iamSvc.GrantUserRole(adminCtx, "subadmin", interfaces.GrantUserRoleRequest{RoleID: subIAMRole.ID})
	require.NoError(t, err)

	subCtx := webUserCtx("subadmin", false)

	// 1. 超过委派上限创建角色（包含 kb.delete）必须被拒绝
	_, err = iamSvc.CreateRole(subCtx, interfaces.CreateRoleRequest{
		Code: "too_wide",
		Name: "越权角色",
		Kind: types.RoleKindBusiness,
		Permissions: []interfaces.RolePermissionInput{
			{Action: string(policy.KBDelete), Allowed: true},
		},
	})
	require.Error(t, err)

	// 2. 在委派上限内创建业务角色应当成功
	readerRole, err := iamSvc.CreateRole(subCtx, interfaces.CreateRoleRequest{
		Code:            "dept_reader",
		Name:            "部门只读",
		Kind:            types.RoleKindBusiness,
		AssignableToKey: true,
		Permissions: []interfaces.RolePermissionInput{
			{Action: string(policy.KBView), Allowed: true},
			{Action: string(policy.SearchExecute), Allowed: true},
		},
	})
	require.NoError(t, err)

	// 3. 给自己授角色必须被拒绝（防自我提权）
	_, err = iamSvc.GrantUserRole(subCtx, "subadmin", interfaces.GrantUserRoleRequest{RoleID: readerRole.ID})
	require.Error(t, err)

	// 4. 给管理范围外的 bob 授角色必须被拒绝
	_, err = iamSvc.GrantUserRole(subCtx, "bob", interfaces.GrantUserRoleRequest{RoleID: readerRole.ID})
	require.Error(t, err)

	// 5. 给管理范围内的 alice 授角色应当成功
	_, err = iamSvc.GrantUserRole(subCtx, "alice", interfaces.GrantUserRoleRequest{RoleID: readerRole.ID})
	require.NoError(t, err)

	// 6. 给范围外的 kb-2 授权必须被拒绝，给范围内的 kb-1 授权应当成功
	_, err = iamSvc.UpsertKBRoleGrant(subCtx, "kb-2", interfaces.UpsertKBRoleGrantRequest{
		RoleID: readerRole.ID,
		Mode:   types.GrantModeInherit,
	})
	require.Error(t, err)

	_, err = iamSvc.UpsertKBRoleGrant(subCtx, "kb-1", interfaces.UpsertKBRoleGrantRequest{
		RoleID: readerRole.ID,
		Mode:   types.GrantModeInherit,
	})
	require.NoError(t, err)
}

func TestServiceAccountIAMKeyAndPersonalCredentialsRevocation(t *testing.T) {
	db := setupUnifiedIAMTestDB(t)
	iamSvc := NewIAMService(db, nil)
	saSvc := NewServiceAccountService(db, nil)
	apiKeyRepo := repository.NewAPIKeyRepository(db)
	apiKeySvc := NewAPIKeyService(apiKeyRepo, db)
	mcpRepo := repository.NewMCPEndpointRepository(db)
	mcpSvc := NewMCPEndpointService(mcpRepo, nil, db)

	adminCtx := webUserCtx("admin", true)

	// 创建业务角色并授予 kb-1
	bizRole, err := iamSvc.CreateRole(adminCtx, interfaces.CreateRoleRequest{
		Code:            "kb_editor",
		Name:            "知识库编辑",
		Kind:            types.RoleKindBusiness,
		AssignableToKey: true,
		Permissions: []interfaces.RolePermissionInput{
			{Action: string(policy.KBView), Allowed: true},
			{Action: string(policy.ContentView), Allowed: true},
			{Action: string(policy.ContentEdit), Allowed: true},
			{Action: string(policy.SearchExecute), Allowed: true},
		},
	})
	require.NoError(t, err)
	_, err = iamSvc.UpsertKBRoleGrant(adminCtx, "kb-1", interfaces.UpsertKBRoleGrantRequest{
		RoleID: bizRole.ID,
		Mode:   types.GrantModeInherit,
	})
	require.NoError(t, err)

	// 服务账号不能绑定纯 business 角色
	sa, err := saSvc.Create(adminCtx, interfaces.CreateServiceAccountRequest{Name: "ci-iam-bot"})
	require.NoError(t, err)
	_, err = saSvc.GrantRole(adminCtx, sa.ID, bizRole.ID)
	require.Error(t, err)

	// 创建 IAM 角色并绑定到服务账号，签发 manage_iam API Key
	iamRole, err := iamSvc.CreateRole(adminCtx, interfaces.CreateRoleRequest{
		Code:            "sa_iam_ops",
		Name:            "自动化权限同步",
		Kind:            types.RoleKindIAM,
		AssignableToKey: true,
		Permissions: []interfaces.RolePermissionInput{
			{Action: string(policy.IAMRoleRead), Allowed: true},
			{Action: string(policy.IAMRoleAssignmentRead), Allowed: true},
			{Action: string(policy.IAMRoleAssignmentGrant), Allowed: true},
			{Action: string(policy.KBView), Allowed: false, Delegable: true},
			{Action: string(policy.ContentView), Allowed: false, Delegable: true},
			{Action: string(policy.ContentEdit), Allowed: false, Delegable: true},
			{Action: string(policy.SearchExecute), Allowed: false, Delegable: true},
		},
		Scopes: []interfaces.RoleScopeInput{
			{ResourceType: "all", ResourceID: "*"},
		},
	})
	require.NoError(t, err)
	sar, err := saSvc.GrantRole(adminCtx, sa.ID, iamRole.ID)
	require.NoError(t, err)
	saPreview, err := saSvc.PreviewKeyScope(adminCtx, sa.ID, interfaces.IssueServiceAccountKeyRequest{
		ServiceAccountRoleIDs: []string{sar.ID}, ActionMode: types.ActionModeRestricted, AllowedActions: []string{string(policy.IAMRoleRead)},
	})
	require.NoError(t, err)
	require.Equal(t, []string{string(policy.IAMRoleRead)}, saPreview.EffectiveActions)
	require.Contains(t, saPreview.AvailableActions, string(policy.IAMRoleAssignmentGrant))
	require.Empty(t, saPreview.AvailableKnowledgeBases)
	saKeyRes, err := saSvc.IssueKey(adminCtx, sa.ID, interfaces.IssueServiceAccountKeyRequest{
		Name:                  "sync-bot-key",
		ServiceAccountRoleIDs: []string{sar.ID},
		Capabilities:          []string{string(types.APIKeyCapabilityManageIAM)},
		ActionMode:            types.ActionModeInherit,
	})
	require.NoError(t, err)

	// 使用服务账号 API Key 远程为 alice 授予 bizRole
	saKeyCtx := types.WithAPIKeyScope(context.Background(), types.APIKeyScope{
		KeyID:        saKeyRes.APIKey.ID,
		HolderType:   types.HolderTypeServiceAccount,
		HolderID:     sa.ID,
		ScopeType:    types.APIKeyScopeApplication,
		Capabilities: saKeyRes.APIKey.Capabilities,
		ActionMode:   types.ActionModeInherit,
	})
	aliceUR, err := iamSvc.GrantUserRole(saKeyCtx, "alice", interfaces.GrantUserRoleRequest{RoleID: bizRole.ID})
	require.NoError(t, err)

	// alice 预览凭据范围，并将个人 API Key 与 MCP 端点裁剪为只读
	aliceCtx := webUserCtx("alice", false)
	preview, err := iamSvc.PreviewMyCredentialScope(aliceCtx, interfaces.CredentialScopePreviewRequest{
		CredentialType:   "api_key",
		UserRoleIDs:      []string{aliceUR.ID},
		KnowledgeBaseIDs: []string{"kb-1"},
		ActionMode:       types.ActionModeRestricted,
		AllowedActions:   []string{string(policy.KBView), string(policy.SearchExecute)},
	})
	require.NoError(t, err)
	require.Len(t, preview.EffectiveKnowledgeBases, 1)
	require.Equal(t, []string{string(policy.KBView), string(policy.SearchExecute)}, preview.EffectiveActions)

	keyRes, err := apiKeySvc.CreateMyAPIKey(aliceCtx, interfaces.APIKeyCreateRequest{
		OwnerID:          "alice",
		HolderUserID:     "alice",
		HolderType:       types.HolderTypeUser,
		HolderID:         "alice",
		UserRoleIDs:      []string{aliceUR.ID},
		ActionMode:       types.ActionModeRestricted,
		AllowedActions:   []string{string(policy.KBView), string(policy.SearchExecute)},
		ScopeType:        types.APIKeyScopeApplication,
		Name:             "alice-readonly-key",
		KnowledgeBaseIDs: []string{"kb-1"},
		Capabilities:     []string{string(types.APIKeyCapabilityRetrieve)},
	})
	require.NoError(t, err)

	exp := time.Now().Add(24 * time.Hour)
	ep, token, err := mcpSvc.Create(aliceCtx, &types.MCPEndpoint{
		Name:             "alice-readonly-mcp",
		Enabled:          true,
		UserRoleIDs:      []string{aliceUR.ID},
		ActionMode:       types.ActionModeRestricted,
		AllowedActions:   types.StringArray{string(policy.KBView), string(policy.SearchExecute)},
		KnowledgeBaseIDs: types.StringArray{"kb-1"},
		Tools:            types.StringArray{types.MCPEndpointToolSearchKnowledge},
		ExpiresAt:        &exp,
	})
	require.NoError(t, err)
	require.NotEmpty(t, token)

	// 裁剪后的 API Key 允许 search.execute，拒绝 content.edit。
	store := access.PermissionStore{DB: db}
	keyCallCtx := types.WithCaller(context.Background(), types.Caller{})
	keyCallCtx = types.WithPrincipal(keyCallCtx, types.Principal{Type: types.PrincipalApplication, ID: "1"})
	keyCallCtx = types.WithAPIKeyScope(keyCallCtx, types.APIKeyScope{
		KeyID:            keyRes.APIKey.ID,
		HolderType:       types.HolderTypeUser,
		HolderID:         "alice",
		ScopeType:        types.APIKeyScopeApplication,
		KnowledgeBaseIDs: types.StringArray{"kb-1"},
		Capabilities:     keyRes.APIKey.Capabilities,
		ActionMode:       types.ActionModeRestricted,
		AllowedActions:   types.StringArray{string(policy.KBView), string(policy.SearchExecute)},
	})
	searchCtx := access.WithPolicy(keyCallCtx, store, policy.SearchExecute)
	ok, err := access.CheckPolicy(searchCtx, "kb-1", policy.SearchExecute)
	require.NoError(t, err)
	require.True(t, ok)

	editCtx := access.WithPolicy(keyCallCtx, store, policy.ContentEdit)
	ok, err = access.CheckPolicy(editCtx, "kb-1", policy.ContentEdit)
	require.NoError(t, err)
	require.False(t, ok)

	// 撤销 alice 的 user_role 后，旧 API Key 立刻失效；即使重新授予同一角色，旧 API Key 也不会复活
	require.NoError(t, iamSvc.RevokeUserRole(adminCtx, "alice", aliceUR.ID))
	searchCtxAfterRevoke := access.WithPolicy(keyCallCtx, store, policy.SearchExecute)
	ok, err = access.CheckPolicy(searchCtxAfterRevoke, "kb-1", policy.SearchExecute)
	require.NoError(t, err)
	require.False(t, ok)

	// MCP 端点角色绑定也已被清理
	var mcpRoleCnt int64
	require.NoError(t, db.Table("mcp_endpoint_roles").Where("endpoint_id = ?", ep.ID).Count(&mcpRoleCnt).Error)
	require.Equal(t, int64(0), mcpRoleCnt)
	var pending int64
	require.NoError(t, db.Table("api_keys").Where("id = ? AND authorization_status = ?", keyRes.APIKey.ID, types.CredentialPendingAssignment).Count(&pending).Error)
	require.Equal(t, int64(1), pending)
	_, err = mcpSvc.Authenticate(aliceCtx, ep.ID, token)
	require.ErrorIs(t, err, ErrMCPEndpointDisabled)

	// 重新授予同一角色，生成新 user_role ID，旧 API Key 依然不能访问
	rebound, err := iamSvc.GrantUserRole(adminCtx, "alice", interfaces.GrantUserRoleRequest{RoleID: bizRole.ID})
	require.NoError(t, err)
	searchCtxAfterRegrant := access.WithPolicy(keyCallCtx, store, policy.SearchExecute)
	ok, err = access.CheckPolicy(searchCtxAfterRegrant, "kb-1", policy.SearchExecute)
	require.NoError(t, err)
	require.False(t, ok)
	updated, err := apiKeySvc.UpdateMyAPIKey(aliceCtx, interfaces.APIKeyUpdateRequest{APIKeyID: keyRes.APIKey.ID, Name: "rebound", UserRoleIDs: []string{rebound.ID}, KnowledgeBaseIDs: []string{"kb-1"}, Capabilities: []string{"retrieve"}})
	require.NoError(t, err)
	require.Equal(t, []string{rebound.ID}, updated.UserRoleIDs)
	require.Equal(t, types.CredentialRoleBound, updated.AuthorizationStatus)
}
