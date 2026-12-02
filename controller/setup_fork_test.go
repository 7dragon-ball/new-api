package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// [FORK] 兜底守卫：库中已有用户时 PostSetup 必须拒绝，避免初始化探测误判（如角色迁移
// 未产出 1000）时 /api/setup 被重新开放、未登录者据此新建管理员。
func TestPostSetupRejectsWhenUsersAlreadyExist(t *testing.T) {
	// 建库并写入一个用户，模拟「已有数据的存量库」。
	_, _ = setupSecurityEnrollmentTest(t)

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
