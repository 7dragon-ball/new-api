package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// [FORK] 兜底守卫：库中已有「管理员及以上」用户时 PostSetup 必须拒绝，避免初始化探测误判
// （如角色迁移未产出 1000）时 /api/setup 被重新开放、未登录者据此新建管理员。
func TestPostSetupRejectsWhenAdminsAlreadyExist(t *testing.T) {
	admin, _ := setupSecurityEnrollmentTest(t)
	// 守卫只认「管理员及以上」，把夹具里的普通成员提为普通管理员(10)。
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", admin.Id).Update("role", common.RoleAdminUser).Error)

	previousSetup := constant.Setup
	constant.Setup = false
	t.Cleanup(func() { constant.Setup = previousSetup })

	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/setup",
		strings.NewReader(`{"username":"attacker","password":"AttackerPass1!","confirmPassword":"AttackerPass1!"}`))
	c.Request.Header.Set("Content-Type", "application/json")

	PostSetup(c)

	assert.Contains(t, response.Body.String(), "already initialized")

	var created int64
	require.NoError(t, model.DB.Model(&model.User{}).Where("username = ?", "attacker").Count(&created).Error)
	assert.EqualValues(t, 0, created)
}

// [FORK] R1 回归：首装窗口期（constant.Setup=false）被匿名抢注的普通成员(role=1)不得阻塞初始化。
// 守卫只统计 role>=RoleAdminUser，普通成员不算「已初始化」；否则一次抢注就让 PostSetup 永久
// 拒绝，而 RootUserExists()（只认 role>=100）又判未初始化，部署既初始化不了、也注册不出管理员。
func TestPostSetupSucceedsWhenOnlyMembersExist(t *testing.T) {
	member, _ := setupSecurityEnrollmentTest(t) // 库中已有一个 role=1 的抢注用户
	// 真实注册走 model.User.Insert，会分配随机 aff_code；夹具直接 DB.Create 留空，这里补上以还原
	// 真实库（aff_code 有唯一索引，空值会与 PostSetup 建的内置账号相撞）。
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", member.Id).Update("aff_code", "member-aff").Error)
	require.NoError(t, model.DB.AutoMigrate(&model.Setup{}))

	previousSetup := constant.Setup
	previousOptions := common.OptionMap
	constant.Setup = false
	common.OptionMap = map[string]string{}
	t.Cleanup(func() {
		constant.Setup = previousSetup
		common.OptionMap = previousOptions
	})

	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/setup",
		strings.NewReader(`{"username":"sysadmin","password":"BootstrapPass1!","confirmPassword":"BootstrapPass1!","SelfUseModeEnabled":true,"DemoSiteEnabled":false}`))
	c.Request.Header.Set("Content-Type", "application/json")

	PostSetup(c)

	assert.True(t, constant.Setup)
	assert.Contains(t, response.Body.String(), "initialized successfully")

	var root model.User
	require.NoError(t, model.DB.Where("username = ?", "sysadmin").First(&root).Error)
	assert.Equal(t, common.RoleSystemUser, root.Role)
	assert.Equal(t, common.UserStatusEnabled, root.Status)
}
