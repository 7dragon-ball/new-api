package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 模型策略的推理拦截：覆盖「钉渠道不能绕过」与「下架优先于允许策略」两条。
func setupPolicyMiddlewareDB(t *testing.T) {
	t.Helper()
	previousDB := model.DB
	previousRedis := common.RedisEnabled
	previousMemory := common.MemoryCacheEnabled

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "policy-mw.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.Model{}, &model.User{}, &model.Department{},
		&model.ModelPolicy{}, &model.ModelPolicyModel{}, &model.ModelPolicyTarget{},
		&model.SystemTask{},
	))
	model.DB = db
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	// 快照是包级全局：进用例前清空，退出时再清一次，避免漏到同包其它用例。
	model.ResetModelPolicyCacheForTest()
	t.Cleanup(func() {
		model.ResetModelPolicyCacheForTest()
		model.DB = previousDB
		common.RedisEnabled = previousRedis
		common.MemoryCacheEnabled = previousMemory
	})
}

func seedDenyPolicyForAll(t *testing.T, modelNames ...string) {
	t.Helper()
	policy := model.ModelPolicy{
		Name:      fmt.Sprintf("deny-all-%s", modelNames[0]),
		Effect:    model.PolicyEffectDeny,
		Enabled:   true,
		TargetAll: true,
	}
	require.NoError(t, model.DB.Create(&policy).Error)
	for _, name := range modelNames {
		row := model.Model{ModelName: name, Status: 1}
		require.NoError(t, model.DB.Create(&row).Error)
		require.NoError(t, model.DB.Create(&model.ModelPolicyModel{PolicyId: policy.Id, ModelId: row.Id}).Error)
	}
}

func seedAllowPolicy(t *testing.T, modelName string) {
	t.Helper()
	row := model.Model{ModelName: modelName, Status: 1}
	require.NoError(t, model.DB.Create(&row).Error)
	policy := model.ModelPolicy{
		Name:    "allow-" + modelName,
		Effect:  model.PolicyEffectAllow,
		Enabled: true,
	}
	require.NoError(t, model.DB.Create(&policy).Error)
	require.NoError(t, model.DB.Create(&model.ModelPolicyModel{PolicyId: policy.Id, ModelId: row.Id}).Error)
}

// runDistribute 构造一条只挂 Distribute 的路由并发一次请求。
// setCtx 用于注入用户身份与钉渠道约束。
func runDistribute(t *testing.T, body string, setCtx func(*gin.Context)) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		if setCtx != nil {
			setCtx(c)
		}
	}, Distribute(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)
	return recorder
}

func TestDistributePolicyBlocksDeniedModel(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupPolicyMiddlewareDB(t)
	seedDefaultAll(t)
	seedDenyPolicyForAll(t, "gpt-4o")
	require.NoError(t, model.InitModelPolicyCache())

	recorder := runDistribute(t, `{"model":"gpt-4o"}`, func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUserRole, common.RoleCommonUser)
	})
	assert.Equal(t, http.StatusForbidden, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "gpt-4o")
}

// role 10 的管理员可以用 `sk-key-<channelId>` 钉渠道，但 role 10 仍应受策略约束，
// 所以判定必须在钉渠道分支之外。
func TestDistributePolicyBlocksPinnedRequestForStaff(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupPolicyMiddlewareDB(t)
	seedDefaultAll(t)
	seedDenyPolicyForAll(t, "gpt-4o")
	require.NoError(t, model.InitModelPolicyCache())

	recorder := runDistribute(t, `{"model":"gpt-4o"}`, func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUserRole, common.RoleAdminUser)
		service.GetChannelConstraints(c).AddPin(dto.ChannelPin{
			ChannelId: 3,
			Source:    dto.PinSourceToken,
			Rank:      dto.PinRankToken,
			RetryMode: dto.PinRetrySingleAttempt,
		})
	})
	assert.Equal(t, http.StatusForbidden, recorder.Code, "钉渠道不能绕过模型策略")
}

// 下架是硬状态：即使有允许策略覆盖，下架模型也不能被「复活」。
func TestDistributeRetiredModelWinsOverAllowPolicy(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupPolicyMiddlewareDB(t)
	// 允许策略 + 模型下架
	row := model.Model{ModelName: "retired-model", Status: 0}
	require.NoError(t, model.DB.Create(&row).Error)
	policy := model.ModelPolicy{Name: "allow-retired", Effect: model.PolicyEffectAllow, Enabled: true, TargetAll: true}
	require.NoError(t, model.DB.Create(&policy).Error)
	require.NoError(t, model.DB.Create(&model.ModelPolicyModel{PolicyId: policy.Id, ModelId: row.Id}).Error)
	require.NoError(t, model.InitModelPolicyCache())

	recorder := runDistribute(t, `{"model":"retired-model"}`, func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUserRole, common.RoleCommonUser)
	})
	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code, "下架拦截优先于允许策略")
}

func TestDistributePolicyAllowsBaselineModel(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupPolicyMiddlewareDB(t)
	seedDefaultAll(t)
	seedDenyPolicyForAll(t, "gpt-4o")
	// 默认「全部」只认 models 表里的精确行
	require.NoError(t, model.DB.Create(&model.Model{ModelName: "claude-3-5-sonnet", Status: 1}).Error)
	require.NoError(t, model.InitModelPolicyCache())

	recorder := runDistribute(t, `{"model":"claude-3-5-sonnet"}`, func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUserRole, common.RoleCommonUser)
	})
	assert.NotEqual(t, http.StatusForbidden, recorder.Code, "未被策略覆盖的模型照旧可用")
}

func TestDistributePolicySkipsSystemAdmin(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupPolicyMiddlewareDB(t)
	seedDefaultAll(t)
	seedDenyPolicyForAll(t, "gpt-4o")
	require.NoError(t, model.InitModelPolicyCache())

	recorder := runDistribute(t, `{"model":"gpt-4o"}`, func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUserRole, common.RoleSystemUser)
	})
	assert.NotEqual(t, http.StatusForbidden, recorder.Code, "role 1000 不受策略限制")
}

// stringsReader 避免额外 import（测试只读一次 body）。

// seedDefaultAll 建一条「全部模型」的默认策略。缺它时判定 fail-closed，
// 用例会莫名其妙拿到 403。
func seedDefaultAll(t *testing.T) {
	t.Helper()
	require.NoError(t, model.DB.Create(&model.ModelPolicy{
		Name: "默认策略", Effect: model.PolicyEffectAllow, Enabled: true,
		TargetAll: true, AllModels: true, IsDefault: true,
	}).Error)
}

// 默认「全部模型」也只认 models 表里的精确行：未建档的上游模型名必须被拒。
func TestDistributeRejectsUncatalogedModel(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupPolicyMiddlewareDB(t)
	seedDefaultAll(t)
	require.NoError(t, model.InitModelPolicyCache())

	recorder := runDistribute(t, `{"model":"upstream-only-model"}`, func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUserRole, common.RoleCommonUser)
	})
	assert.Equal(t, http.StatusForbidden, recorder.Code, "默认「全部」只认 models 表里的行")
}
