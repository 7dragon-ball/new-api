package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupPricingPolicyFixture 造两条可定价的上游供应，返回模型名 → (pricing, 清理)。
func setupPricingPolicyFixture(t *testing.T) {
	t.Helper()
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ModelPolicy{}, &model.ModelPolicyModel{}, &model.ModelPolicyTarget{}))

	require.NoError(t, db.Create(&model.User{
		Id:       1201,
		Username: "pricing-policy-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
		AffCode:  "ppol",
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Name:   "pricing-policy-channel",
		Type:   constant.ChannelTypeOpenAI,
		Key:    "fixture",
		Group:  "default",
		Status: common.ChannelStatusEnabled,
		Models: "pricing-denied-model,pricing-open-model",
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "pricing-denied-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "pricing-open-model", ChannelId: 1, Enabled: true},
	}).Error)
	require.NoError(t, db.Create(&[]model.Model{
		{ModelName: "pricing-denied-model", Status: 1},
		{ModelName: "pricing-open-model", Status: 1},
	}).Error)
	model.InvalidatePricingCache()
	t.Cleanup(model.InvalidatePricingCache)
}

func pricingNamesIn(t *testing.T, recorder *httptest.ResponseRecorder) []string {
	var body struct {
		Success bool            `json:"success"`
		Data    []model.Pricing `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.True(t, body.Success)
	names := make([]string, 0, len(body.Data))
	for _, p := range body.Data {
		names = append(names, p.ModelName)
	}
	return names
}

func TestGetPricingFiltersByPolicy(t *testing.T) {
	setupPricingPolicyFixture(t)

	var denied model.Model
	require.NoError(t, model.DB.Where("model_name = ?", "pricing-denied-model").First(&denied).Error)
	// 默认策略 = 全部模型，否则 fail-closed 会把两个模型都拦掉
	require.NoError(t, model.DB.Create(&model.ModelPolicy{
		Name: "默认策略", Effect: model.PolicyEffectAllow, Enabled: true,
		TargetAll: true, AllModels: true, IsDefault: true,
	}).Error)
	policy := model.ModelPolicy{Name: "pricing-deny", Effect: model.PolicyEffectDeny, Enabled: true, TargetAll: true}
	require.NoError(t, model.DB.Create(&policy).Error)
	require.NoError(t, model.DB.Create(&model.ModelPolicyModel{PolicyId: policy.Id, ModelId: denied.Id}).Error)
	require.NoError(t, model.InitModelPolicyCache())
	// 快照是包级全局：不清掉会漏到同包不关心策略的用例（Responses 流式计费）
	t.Cleanup(model.ResetModelPolicyCacheForTest)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
	ctx.Set("id", 1201)
	common.SetContextKey(ctx, constant.ContextKeyUserRole, common.RoleCommonUser)

	GetPricing(ctx)

	names := pricingNamesIn(t, recorder)
	assert.NotContains(t, names, "pricing-denied-model", "被策略禁止的模型不下发到广场")
	assert.Contains(t, names, "pricing-open-model")
}

// 新语义：允许策略是纯加法，不会把默认范围内的模型从别人那里拿走；
// 未登录用户看到的就是默认策略的范围。
func TestGetPricingAnonymousSeesDefaultScope(t *testing.T) {
	setupPricingPolicyFixture(t)

	var target model.Model
	require.NoError(t, model.DB.Where("model_name = ?", "pricing-denied-model").First(&target).Error)
	require.NoError(t, model.DB.Create(&model.User{
		Id: 1202, Username: "whitelisted", Password: "password", Group: "default",
		Status: common.UserStatusEnabled, AffCode: "wht2",
	}).Error)
	// 默认策略只含 pricing-open-model；pricing-denied-model 只能靠允许策略授权。
	defaultPolicy := model.ModelPolicy{
		Name: "默认策略", Effect: model.PolicyEffectAllow, Enabled: true, TargetAll: true, IsDefault: true,
	}
	require.NoError(t, model.DB.Create(&defaultPolicy).Error)
	// 默认策略收窄到只含 pricing-open-model：模型范围由 all_models 表达。
	require.NoError(t, model.DB.Model(&defaultPolicy).Update("all_models", false).Error)
	var open model.Model
	require.NoError(t, model.DB.Where("model_name = ?", "pricing-open-model").First(&open).Error)
	require.NoError(t, model.DB.Create(&model.ModelPolicyModel{PolicyId: defaultPolicy.Id, ModelId: open.Id}).Error)

	policy := model.ModelPolicy{Name: "pricing-allow", Effect: model.PolicyEffectAllow, Enabled: true}
	require.NoError(t, model.DB.Create(&policy).Error)
	require.NoError(t, model.DB.Create(&model.ModelPolicyModel{PolicyId: policy.Id, ModelId: target.Id}).Error)
	require.NoError(t, model.DB.Create(&model.ModelPolicyTarget{
		PolicyId: policy.Id, SubjectType: model.PolicySubjectUser, SubjectId: 1202,
	}).Error)
	require.NoError(t, model.InitModelPolicyCache())
	// 快照是包级全局：不清掉会漏到同包不关心策略的用例（Responses 流式计费）
	t.Cleanup(model.ResetModelPolicyCacheForTest)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)

	GetPricing(ctx)

	names := pricingNamesIn(t, recorder)
	assert.NotContains(t, names, "pricing-denied-model",
		"不在默认范围、且未登录用户没被允许策略命中 → 不下发")
	assert.Contains(t, names, "pricing-open-model", "默认范围内的模型对未登录用户可见")
}
