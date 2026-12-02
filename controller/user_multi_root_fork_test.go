package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCreateUserSystemAdminCanCreateSuperAdmin(t *testing.T) {
	operator, identity, _ := setupAdminUserTest(t)
	// [FORK] 四档角色：只有系统管理员(1000)能创建超级管理员(100)。
	require.NoError(t, model.DB.Model(operator).Update("role", common.RoleSystemUser).Error)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))

	proof := issueSecurityEnrollmentProof(t, identity,
		service.VerificationOperation{Scope: service.VerificationScopeAdminUserCreate, Context: []byte(`{"role":100}`)},
		service.VerificationMethodPassword)

	body := `{"username":"second-root","password":"root-password-1","role":100}`
	response := adminUserRequest(http.MethodPost, "/api/user/", body, proof, identity, common.RoleSystemUser, nil, CreateUser)

	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.True(t, result.Success, "message=%s", result.Message)

	var created model.User
	require.NoError(t, model.DB.Where("username = ?", "second-root").First(&created).Error)
	assert.Equal(t, common.RoleRootUser, created.Role)
}

func TestCreateUserAdminCannotCreateRoot(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	// role=10 的 operator 拿不到 admin.user.create proof 也无所谓：
	// 等级检查必须在 proof 之前就拒掉，否则这本身就是提权漏洞。
	body := `{"username":"escalated-root","password":"root-password-1","role":100}`
	response := adminUserRequest(http.MethodPost, "/api/user/", body, "", identity, common.RoleAdminUser, nil, CreateUser)

	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.False(t, result.Success)

	var count int64
	require.NoError(t, model.DB.Model(&model.User{}).Where("username = ?", "escalated-root").Count(&count).Error)
	assert.Zero(t, count)
}

// setupMultiRootManageTest 准备 manage 路径的全部前置：一个真实的系统管理员(1000)操作者，
// 以及已初始化的 authz enforcer（demote 分支会调 authz.ReloadPolicy）。
func setupMultiRootManageTest(t *testing.T) (*gorm.DB, service.AuthIdentity) {
	t.Helper()
	db := setupManageUserTestDB(t)
	previousMaster := common.IsMasterNode
	common.IsMasterNode = false
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	require.NoError(t, authz.Init(db))
	operator := createQuotaTestOperator(t, db, common.RoleSystemUser)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))
	bundle, err := service.CreateLoginSession(operator.Id, "password", "127.0.0.1", "multi-root-test")
	require.NoError(t, err)
	identity, err := service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	return db, identity
}

func createManagedCommonUser(t *testing.T, db *gorm.DB, username string) model.User {
	t.Helper()
	user := model.User{
		Username: username, Password: "managed-password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: username + "-aff",
	}
	require.NoError(t, db.Create(&user).Error)
	return user
}

// manageAsOperator 走完整 ManageUser 路径：先用 manage scope 的 proof，再调 handler。
// context 拼法与上游 controller/user_manage_test.go:143 一致。
func manageAsOperator(t *testing.T, identity service.AuthIdentity, targetID int, action string) securityEnrollmentResponse {
	t.Helper()
	context := fmt.Sprintf(`{"user_id":%d,"action":%q}`, targetID, action)
	proof := issueSecurityEnrollmentProof(t, identity,
		service.VerificationOperation{Scope: service.VerificationScopeAdminUserManage, Context: []byte(context)},
		service.VerificationMethodPassword)
	recorder := performVerifiedManageUserRequestAs(t, fmt.Sprintf(`{"id":%d,"action":%q}`, targetID, action), identity, proof, common.RoleSystemUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
	return result
}

// deleteAsOperator 的 action 走的是独立 scope（controller/user.go 的 case "delete"），
// 拿 manage scope 的 proof 会在 proof 阶段就返回 SECURITY_PROOF_SCOPE_MISMATCH，
// 压根到不了模型守卫。
func deleteAsOperator(t *testing.T, identity service.AuthIdentity, targetID int) securityEnrollmentResponse {
	t.Helper()
	proof := issueSecurityEnrollmentProof(t, identity,
		service.VerificationOperation{Scope: service.VerificationScopeAdminUserDelete, Context: []byte(fmt.Sprintf(`{"user_id":%d}`, targetID))},
		service.VerificationMethodPassword)
	recorder := performVerifiedManageUserRequestAs(t, fmt.Sprintf(`{"id":%d,"action":"delete"}`, targetID), identity, proof, common.RoleSystemUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
	return result
}

func TestManageUserGrantRootAndRevokeRoot(t *testing.T) {
	db, identity := setupMultiRootManageTest(t)
	target := createManagedCommonUser(t, db, "managed-to-promote")

	// 此刻系统里只有操作者 1 个系统管理员(1000)。grant_root 让 target 变超级管理员(100)，
	// revoke_root 才有空间成功。
	result := manageAsOperator(t, identity, target.Id, "grant_root")
	require.True(t, result.Success, "message=%s", result.Message)

	var after model.User
	require.NoError(t, db.First(&after, target.Id).Error)
	assert.Equal(t, common.RoleRootUser, after.Role)

	result = manageAsOperator(t, identity, target.Id, "revoke_root")
	require.True(t, result.Success, "message=%s", result.Message)
	require.NoError(t, db.First(&after, target.Id).Error)
	assert.Equal(t, common.RoleCommonUser, after.Role)
}

// [FORK] 四档角色：系统管理员(1000)之上无更高角色，任何针对它的 manage/delete
// 都会在越级检查处被拒；「最后一个 enabled root(1000)」不变量现由模型层直接守护
// （见 model/user_multi_root_fork_test.go），产品路径已无法触达。
func TestManageUserCannotOperateOnSystemAdmin(t *testing.T) {
	db, identity := setupMultiRootManageTest(t)
	var operator model.User
	require.NoError(t, db.First(&operator, identity.UserID).Error)
	require.Equal(t, common.RoleSystemUser, operator.Role)

	for _, action := range []string{"revoke_root", "disable", "demote"} {
		result := manageAsOperator(t, identity, operator.Id, action)
		assert.False(t, result.Success, "action=%s", action)
		assert.Contains(t, result.Message, "No permission to update users of same or higher permission level", "action=%s", action)
	}

	// delete 走独立 scope（见 deleteAsOperator 的注释）
	deleted := deleteAsOperator(t, identity, operator.Id)
	assert.False(t, deleted.Success)
	assert.Contains(t, deleted.Message, "No permission to update users of same or higher permission level")

	var after model.User
	require.NoError(t, db.First(&after, operator.Id).Error)
	assert.Equal(t, common.RoleSystemUser, after.Role)
	assert.Equal(t, common.UserStatusEnabled, after.Status)
}

func TestManageUserDemoteStillRejectsRoot(t *testing.T) {
	db, identity := setupMultiRootManageTest(t)
	target := createManagedCommonUser(t, db, "managed-super-admin")
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", target.Id).Update("role", common.RoleRootUser).Error)

	// demote 对超级管理员(100)的硬拒保持上游语义，多 super admin 撤销走 revoke_root。
	result := manageAsOperator(t, identity, target.Id, "demote")
	assert.False(t, result.Success)
	assert.Contains(t, result.Message, "Cannot demote super administrator user")

	var after model.User
	require.NoError(t, db.First(&after, target.Id).Error)
	assert.Equal(t, common.RoleRootUser, after.Role)
}

func TestManageUserGrantRootRequiresProof(t *testing.T) {
	db, identity := setupMultiRootManageTest(t)
	target := createManagedCommonUser(t, db, "managed-no-proof")

	// 只发 body、不带 X-Security-Proof，直接调 handler。
	recorder := performVerifiedManageUserRequestAs(t, fmt.Sprintf(`{"id":%d,"action":"grant_root"}`, target.Id), identity, "", common.RoleSystemUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
	assert.False(t, result.Success)
	assert.Equal(t, "SECURITY_PROOF_REQUIRED", result.Code)

	var after model.User
	require.NoError(t, db.First(&after, target.Id).Error)
	assert.Equal(t, common.RoleCommonUser, after.Role)
}

// [FORK] 四档角色：超级管理员(100)与系统管理员(1000)功能同权，但 100 管不了 100/1000。
// 给普通用户 grant_root 时 canManageTargetRole(100,1)=true 会放行到 case，随后被
// canManageTargetRole(100,100)=false 拦下；对 1000 目标的任何 manage/delete 则在更早
// 的统一越级检查处被拒。这是「数值大管数值小、同级互不可操作」的边界回归。
func TestManageUserSuperAdminCannotGrantRootNorOperateSystemAdmin(t *testing.T) {
	db, _ := setupMultiRootManageTest(t)

	superAdmin := model.User{
		Username: "legacy-root", Password: "legacy-root-hash", Role: common.RoleRootUser,
		Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "legacy-root-aff",
	}
	require.NoError(t, db.Create(&superAdmin).Error)
	require.NoError(t, model.PublishUserAuthCache(superAdmin.Id))
	bundle, err := service.CreateLoginSession(superAdmin.Id, "password", "127.0.0.1", "multi-root-test")
	require.NoError(t, err)
	identity, err := service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)

	manageAs := func(tt *testing.T, targetID int, action string) securityEnrollmentResponse {
		tt.Helper()
		context := fmt.Sprintf(`{"user_id":%d,"action":%q}`, targetID, action)
		proof := issueSecurityEnrollmentProof(tt, identity,
			service.VerificationOperation{Scope: service.VerificationScopeAdminUserManage, Context: []byte(context)},
			service.VerificationMethodPassword)
		recorder := performVerifiedManageUserRequestAs(tt,
			fmt.Sprintf(`{"id":%d,"action":%q}`, targetID, action), identity, proof, common.RoleRootUser)
		var result securityEnrollmentResponse
		require.NoError(tt, common.Unmarshal(recorder.Body.Bytes(), &result))
		return result
	}

	// 1) 100 不能把普通用户提成超级管理员(100)。
	managed := createManagedCommonUser(t, db, "managed-by-super-admin")
	result := manageAs(t, managed.Id, "grant_root")
	assert.False(t, result.Success)
	assert.Contains(t, result.Message, "Regular administrators cannot grant super administrator")
	var managedAfter model.User
	require.NoError(t, db.First(&managedAfter, managed.Id).Error)
	assert.Equal(t, common.RoleCommonUser, managedAfter.Role)

	// 2) 100 不能对系统管理员(1000)做任何管理动作。
	var systemAdmin model.User
	require.NoError(t, db.Where("role = ?", common.RoleSystemUser).First(&systemAdmin).Error)
	for _, action := range []string{"disable", "demote", "revoke_root"} {
		blocked := manageAs(t, systemAdmin.Id, action)
		assert.False(t, blocked.Success, "action=%s", action)
		assert.Contains(t, blocked.Message, "No permission to update users of same or higher permission level", "action=%s", action)
	}
	var systemAdminAfter model.User
	require.NoError(t, db.First(&systemAdminAfter, systemAdmin.Id).Error)
	assert.Equal(t, common.RoleSystemUser, systemAdminAfter.Role)
	assert.Equal(t, common.UserStatusEnabled, systemAdminAfter.Status)
}

// performVerifiedManageUserRequestAs 与上游 performVerifiedManageUserRequest 相同，
// 只把 context 里的 role 参数化——那条把 role 写死成 RoleRootUser，测不了
// 「非 root 调用 grant_root」。
func performVerifiedManageUserRequestAs(t *testing.T, body string, identity service.AuthIdentity, proof string, role int) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/manage", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if proof != "" {
		c.Request.Header.Set("X-Security-Proof", proof)
	}
	c.Set("id", identity.UserID)
	c.Set("role", role)
	c.Set("username", "manage-operator")
	c.Set("session_id", identity.SessionID)
	c.Set("auth_version", identity.UserAuthVersion)
	c.Set("session_version", identity.SessionVersion)
	c.Set(common.RequestIdKey, "multi-root-test-request")
	ManageUser(c)
	return recorder
}

// role=10 是上游 promote 能造出的「普通管理员」。产品模型里不该存在，但历史库里
// 可能有。它的 proof 层（state.Role < RoleAdminUser）与 canManageTargetRole(10,1)
// 都会放行，所以 grant_root 里那句 myRole 检查是链路上唯一的一道闸。
func TestManageUserAdminCannotGrantRoot(t *testing.T) {
	db, _ := setupMultiRootManageTest(t)

	admin := model.User{
		Username: "legacy-admin", Password: "legacy-admin-hash", Role: common.RoleAdminUser,
		Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "legacy-admin-aff",
	}
	require.NoError(t, db.Create(&admin).Error)
	require.NoError(t, model.PublishUserAuthCache(admin.Id))
	bundle, err := service.CreateLoginSession(admin.Id, "password", "127.0.0.1", "multi-root-test")
	require.NoError(t, err)
	adminIdentity, err := service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)

	target := createManagedCommonUser(t, db, "managed-by-admin")
	context := fmt.Sprintf(`{"user_id":%d,"action":"grant_root"}`, target.Id)
	proof := issueSecurityEnrollmentProof(t, adminIdentity,
		service.VerificationOperation{Scope: service.VerificationScopeAdminUserManage, Context: []byte(context)},
		service.VerificationMethodPassword)

	recorder := performVerifiedManageUserRequestAs(t,
		fmt.Sprintf(`{"id":%d,"action":"grant_root"}`, target.Id), adminIdentity, proof, common.RoleAdminUser)
	var result securityEnrollmentResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
	assert.False(t, result.Success)
	assert.Contains(t, result.Message, "Regular administrators cannot grant super administrator")

	var after model.User
	require.NoError(t, db.First(&after, target.Id).Error)
	assert.Equal(t, common.RoleCommonUser, after.Role)
}
