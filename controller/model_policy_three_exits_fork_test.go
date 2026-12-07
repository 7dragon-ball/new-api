package controller

import (
	"fmt"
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

// 模型广场（/api/pricing）、/v1/models、推理调用（Distribute）三个出口
// 必须给同一个答案，否则会出现「列表看得见、一调就 403」。
// 这里用同一份策略数据分别驱动广场与 /v1/models 的真实 handler，
// 再断言它们与 AllowsModelCached 的结论一致。
// 第四个出口 /api/user/models 的夹具不同（靠 abilities 出候选列表），
// 由 model_list_test.go 的 TestGetUserModelsAppliesModelPolicy 单独钉。
type threeExitsCase struct {
	name string
	// 策略布局
	defaultEffect string
	defaultModels []string // nil + effect 为空表示不建默认策略
	policies      []policyFixtureForController
	// 断言对象
	modelName string
	userID    int
	want      bool
}

type policyFixtureForController struct {
	effect    string
	models    []string
	userIDs   []int
	deptIDs   []int
	targetAll bool
}

// setupThreeExitsDB 建一个同时满足广场与 /v1/models 的库：
// 模型行 + 渠道（让两个出口都有数据）+ 用户。
func setupThreeExitsDB(t *testing.T, c threeExitsCase) {
	t.Helper()
	// 自用模式：不做「必须配了定价才列出」的过滤，让两个列表出口只看策略。
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.ModelPolicy{}, &model.ModelPolicyModel{}, &model.ModelPolicyTarget{},
	))

	// 用户
	require.NoError(t, db.Create(&model.User{
		Id: c.userID, Username: fmt.Sprintf("u%d", c.userID), Password: "password",
		Group: "default", Status: common.UserStatusEnabled,
		AffCode: fmt.Sprintf("aff%d", c.userID),
	}).Error)

	// 被测模型：既要有 models 行（策略认），也要有渠道在供（出口才有数据）
	require.NoError(t, db.Create(&model.Model{
		ModelName: c.modelName, NameRule: model.NameRuleExact, Status: 1,
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Name: "three-exits-channel", Type: constant.ChannelTypeOpenAI, Key: "fixture",
		Group: "default", Status: common.ChannelStatusEnabled, Models: c.modelName,
	}).Error)
	// abilities 让 pricing 能列出该模型
	require.NoError(t, db.Create(&model.Ability{
		Group: "default", Model: c.modelName, ChannelId: 1, Enabled: true,
	}).Error)

	// 默认策略
	if c.defaultEffect != "" {
		allModels := c.defaultModels == nil
		p := model.ModelPolicy{
			Name: "默认策略", Effect: c.defaultEffect, Enabled: true,
			TargetAll: true, AllModels: allModels, IsDefault: true,
		}
		require.NoError(t, db.Create(&p).Error)
		for _, name := range c.defaultModels {
			var row model.Model
			require.NoError(t, db.Where("model_name = ?", name).First(&row).Error)
			require.NoError(t, db.Create(&model.ModelPolicyModel{PolicyId: p.Id, ModelId: row.Id}).Error)
		}
	}

	// 自定义策略
	for i, f := range c.policies {
		p := model.ModelPolicy{
			Name: fmt.Sprintf("p-%s-%d", f.effect, i), Effect: f.effect,
			Enabled: true, TargetAll: f.targetAll,
		}
		require.NoError(t, db.Create(&p).Error)
		for _, name := range f.models {
			var row model.Model
			require.NoError(t, db.Where("model_name = ?", name).First(&row).Error)
			require.NoError(t, db.Create(&model.ModelPolicyModel{PolicyId: p.Id, ModelId: row.Id}).Error)
		}
		for _, uid := range f.userIDs {
			require.NoError(t, db.Create(&model.ModelPolicyTarget{
				PolicyId: p.Id, SubjectType: model.PolicySubjectUser, SubjectId: uid,
			}).Error)
		}
	}
	require.NoError(t, model.InitModelPolicyCache())
	t.Cleanup(model.ResetModelPolicyCacheForTest)
}

// visibleInPricing 调真实的 GetPricing，返回被测模型是否在结果里。
func visibleInPricing(t *testing.T, userID, role int, modelName string) bool {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
	ctx.Set("id", userID)
	common.SetContextKey(ctx, constant.ContextKeyUserRole, role)
	GetPricing(ctx)

	names := pricingNamesIn(t, recorder)
	for _, n := range names {
		if n == modelName {
			return true
		}
	}
	return false
}

// visibleInV1Models 调真实的 ListModels（OpenAI 兼容入口）。
func visibleInV1Models(t *testing.T, userID, role int, modelName string) bool {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	ctx.Set("id", userID)
	common.SetContextKey(ctx, constant.ContextKeyUserRole, role)
	ListModels(ctx, constant.ChannelTypeOpenAI)

	ids := decodeListModelsResponse(t, recorder)
	_, ok := ids[modelName]
	return ok
}

func TestPolicyThreeExitsAgree(t *testing.T) {
	member := common.RoleCommonUser
	cases := []threeExitsCase{
		{
			// 默认策略「全部模型 + 允许」= 基线，三处都应可见
			name:          "默认允许+全部：三处都可见",
			defaultEffect: model.PolicyEffectAllow, modelName: "agree-model", userID: 2001,
			want: true,
		},
		{
			name:          "默认允许+指定不含它：三处都不可见",
			defaultEffect: model.PolicyEffectAllow, defaultModels: []string{},
			modelName: "agree-model", userID: 2001, want: false,
		},
		{
			name:          "禁止策略命中该用户：三处都不可见",
			defaultEffect: model.PolicyEffectAllow,
			policies: []policyFixtureForController{
				{effect: model.PolicyEffectDeny, models: []string{"agree-model"}, userIDs: []int{2001}},
			},
			modelName: "agree-model", userID: 2001, want: false,
		},
		{
			name:          "禁止策略不命中该用户：三处都可见",
			defaultEffect: model.PolicyEffectAllow,
			policies: []policyFixtureForController{
				{effect: model.PolicyEffectDeny, models: []string{"agree-model"}, userIDs: []int{9999}},
			},
			modelName: "agree-model", userID: 2001, want: true,
		},
		{
			name:          "默认禁止+全部：三处都不可见",
			defaultEffect: model.PolicyEffectDeny, modelName: "agree-model", userID: 2001,
			want: false,
		},
		{
			name:          "默认禁止但允许策略放行：三处都可见",
			defaultEffect: model.PolicyEffectDeny,
			policies: []policyFixtureForController{
				{effect: model.PolicyEffectAllow, models: []string{"agree-model"}, targetAll: true},
			},
			modelName: "agree-model", userID: 2001, want: true,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setupThreeExitsDB(t, c)

			inPricing := visibleInPricing(t, c.userID, member, c.modelName)
			inV1 := visibleInV1Models(t, c.userID, member, c.modelName)
			allowed := model.AllowsModelCached(c.userID, 0, member, c.modelName)

			assert.Equal(t, c.want, inPricing, "广场结论")
			assert.Equal(t, c.want, inV1, "/v1/models 结论")
			assert.Equal(t, c.want, allowed, "推理判定结论")
			// 三处互相一致（这条比逐个对 want 更能抓住出口漂移）
			assert.Equal(t, inPricing, inV1, "广场与 /v1/models 必须一致")
			assert.Equal(t, inPricing, allowed, "列表与推理必须一致")
		})
	}
}
