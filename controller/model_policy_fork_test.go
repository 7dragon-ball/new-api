package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupModelPolicyControllerTest(t *testing.T) {
	t.Helper()
	_, _ = setupSecurityEnrollmentTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Model{}, &model.ModelPolicy{}, &model.ModelPolicyModel{}, &model.ModelPolicyTarget{}, &model.SystemTask{}, &model.Ability{}))
	require.NoError(t, model.DB.Exec("DELETE FROM model_policies").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM model_policy_models").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM model_policy_targets").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM models").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM department").Error)
}

// policyRequest 驱动策略 handler，带上 AdminAuth 会填好的上下文。
func policyRequest(t *testing.T, method, path, body string, params gin.Params, handler gin.HandlerFunc) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Params = params
	c.Set("id", 1)
	c.Set("username", "admin")
	c.Set("role", common.RoleRootUser)
	handler(c)

	var decoded map[string]any
	if response.Body.Len() > 0 {
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &decoded), "body=%s", response.Body.String())
	}
	return response, decoded
}

func seedModelRow(t *testing.T, name string) int {
	t.Helper()
	row := model.Model{ModelName: name, Status: 1}
	require.NoError(t, model.DB.Create(&row).Error)
	return row.Id
}

func validPolicyBody(t *testing.T, name string, modelIDs ...int) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"name":        name,
		"description": "",
		"effect":      model.PolicyEffectDeny,
		"enabled":     true,
		"target_all":  true,
		"model_ids":   modelIDs,
		"user_ids":    []int{},
		"dept_ids":    []int{},
	})
	require.NoError(t, err)
	return string(payload)
}

func TestCreateModelPolicyRejectsEmptyName(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedModelRow(t, "policy-model-a")
	_, decoded := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "  ", id), nil, CreateModelPolicy)
	assert.Equal(t, false, decoded["success"])
}

func TestCreateModelPolicyRejectsLongName(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedModelRow(t, "policy-model-a")
	_, decoded := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, strings.Repeat("名", 31), id), nil, CreateModelPolicy)
	assert.Equal(t, false, decoded["success"])
}

func TestCreateModelPolicyRejectsDuplicateName(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedModelRow(t, "policy-model-a")
	_, first := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "dup-name", id), nil, CreateModelPolicy)
	require.Equal(t, true, first["success"])
	_, second := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "dup-name", id), nil, CreateModelPolicy)
	assert.Equal(t, false, second["success"])
	assert.Contains(t, second["message"], "Policy name already exists")
}

func TestCreateModelPolicyRejectsBadEffect(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedModelRow(t, "policy-model-a")
	body := strings.Replace(validPolicyBody(t, "bad-effect", id), `"effect":"deny"`, `"effect":"maybe"`, 1)
	_, decoded := policyRequest(t, http.MethodPost, "/api/model-policies/", body, nil, CreateModelPolicy)
	assert.Equal(t, false, decoded["success"])
}

func TestCreateModelPolicyRejectsNoModels(t *testing.T) {
	setupModelPolicyControllerTest(t)
	_, decoded := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "no-models"), nil, CreateModelPolicy)
	assert.Equal(t, false, decoded["success"])
}

func TestCreateModelPolicyRejectsNoTargets(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedModelRow(t, "policy-model-a")
	body := strings.Replace(validPolicyBody(t, "no-targets", id), `"target_all":true`, `"target_all":false`, 1)
	_, decoded := policyRequest(t, http.MethodPost, "/api/model-policies/", body, nil, CreateModelPolicy)
	assert.Equal(t, false, decoded["success"])
}

func TestCreateModelPolicyAcceptsValid(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedModelRow(t, "policy-model-a")
	_, decoded := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "valid-policy", id), nil, CreateModelPolicy)
	require.Equal(t, true, decoded["success"], "message=%v", decoded["message"])
	data, _ := decoded["data"].(map[string]any)
	require.NotNil(t, data)
	assert.Greater(t, data["id"].(float64), float64(0))
}

func TestListModelPoliciesReturnsTargetCounts(t *testing.T) {
	setupModelPolicyControllerTest(t)
	modelID := seedModelRow(t, "policy-model-a")
	dept := model.Department{Name: "策略测试部门"}
	require.NoError(t, model.DB.Create(&dept).Error)

	body := strings.Replace(validPolicyBody(t, "count-policy", modelID), `"target_all":true`, `"target_all":false`, 1)
	body = strings.Replace(body, `"dept_ids":[]`, `"dept_ids":[`+itoa(dept.Id)+`]`, 1)
	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", body, nil, CreateModelPolicy)
	require.Equal(t, true, created["success"], "message=%v", created["message"])

	_, listed := policyRequest(t, http.MethodGet, "/api/model-policies/?p=1&page_size=10", "", nil, ListModelPolicies)
	require.Equal(t, true, listed["success"])
	page, _ := listed["data"].(map[string]any)
	items, _ := page["items"].([]any)
	require.Len(t, items, 1)
	row, _ := items[0].(map[string]any)
	assert.Equal(t, float64(1), row["model_count"])
	assert.Equal(t, float64(0), row["target_user_count"])
	assert.Equal(t, float64(1), row["target_dept_count"])
}

func TestListModelPoliciesHidesDeletedTargets(t *testing.T) {
	setupModelPolicyControllerTest(t)
	modelID := seedModelRow(t, "policy-model-a")
	dept := model.Department{Name: "将被删除的部门"}
	require.NoError(t, model.DB.Create(&dept).Error)

	body := strings.Replace(validPolicyBody(t, "deleted-target-policy", modelID), `"target_all":true`, `"target_all":false`, 1)
	body = strings.Replace(body, `"dept_ids":[]`, `"dept_ids":[`+itoa(dept.Id)+`]`, 1)
	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", body, nil, CreateModelPolicy)
	require.Equal(t, true, created["success"], "message=%v", created["message"])

	require.NoError(t, model.DB.Delete(&dept).Error)

	_, listed := policyRequest(t, http.MethodGet, "/api/model-policies/?p=1&page_size=10", "", nil, ListModelPolicies)
	page, _ := listed["data"].(map[string]any)
	items, _ := page["items"].([]any)
	require.Len(t, items, 1)
	row, _ := items[0].(map[string]any)
	assert.Equal(t, float64(0), row["target_dept_count"], "已删部门不计入适用对象")
	targets, _ := row["targets"].([]any)
	assert.Empty(t, targets)
}

func TestListModelPoliciesReturnsNoDisplayText(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedModelRow(t, "policy-model-a")
	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "no-text-policy", id), nil, CreateModelPolicy)
	require.Equal(t, true, created["success"])

	_, listed := policyRequest(t, http.MethodGet, "/api/model-policies/?p=1&page_size=10", "", nil, ListModelPolicies)
	page, _ := listed["data"].(map[string]any)
	items, _ := page["items"].([]any)
	require.Len(t, items, 1)
	row, _ := items[0].(map[string]any)
	for _, forbidden := range []string{"target_summary", "scope_text", "effect_text"} {
		assert.NotContains(t, row, forbidden, "网关不下发展示文案，由前端 i18n 组装")
	}
}

func TestModelPolicyOptionsExcludeRuleRows(t *testing.T) {
	setupModelPolicyControllerTest(t)
	require.NoError(t, model.DB.Create(&model.Model{ModelName: "opt-exact", Status: 1}).Error)
	require.NoError(t, model.DB.Create(&model.Model{ModelName: "opt-rule", NameRule: model.NameRulePrefix, Status: 1}).Error)

	_, decoded := policyRequest(t, http.MethodGet, "/api/model-policies/model-options", "", nil, ModelPolicyOptions)
	require.Equal(t, true, decoded["success"])
	rows, _ := decoded["data"].([]any)
	names := make([]string, 0, len(rows))
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		names = append(names, row["model_name"].(string))
	}
	assert.Contains(t, names, "opt-exact")
	assert.NotContains(t, names, "opt-rule", "选择器只列精确行")
}

func TestCreateModelPolicyBumpsSyncTopic(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedModelRow(t, "policy-model-a")
	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "sync-policy", id), nil, CreateModelPolicy)
	require.Equal(t, true, created["success"])

	var count int64
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Where("type = ?", "sync_model_policies").Count(&count).Error)
	assert.Equal(t, int64(1), count, "写策略后要 bump 同步 topic")
}

func TestDeleteModelPolicyRemovesAssociations(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedModelRow(t, "policy-model-a")
	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "to-delete", id), nil, CreateModelPolicy)
	require.Equal(t, true, created["success"])
	policyID := int(created["data"].(map[string]any)["id"].(float64))

	params := gin.Params{{Key: "id", Value: itoa(policyID)}}
	_, deleted := policyRequest(t, http.MethodDelete, "/api/model-policies/"+itoa(policyID), "", params, DeleteModelPolicy)
	require.Equal(t, true, deleted["success"])

	var links int64
	require.NoError(t, model.DB.Model(&model.ModelPolicyModel{}).Where("policy_id = ?", policyID).Count(&links).Error)
	assert.Equal(t, int64(0), links)
}

func TestSetModelPolicyEnabledTogglesFlagWithoutDroppingLinks(t *testing.T) {
	setupModelPolicyControllerTest(t)
	modelID := seedModelRow(t, "policy-model-a")
	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "toggle-policy", modelID), nil, CreateModelPolicy)
	require.Equal(t, true, created["success"])
	policyID := int(created["data"].(map[string]any)["id"].(float64))

	params := gin.Params{{Key: "id", Value: itoa(policyID)}}
	_, toggled := policyRequest(t, http.MethodPut, "/api/model-policies/"+itoa(policyID)+"/enabled", `{"enabled":false}`, params, SetModelPolicyEnabled)
	require.Equal(t, true, toggled["success"], "message=%v", toggled["message"])

	var stored model.ModelPolicy
	require.NoError(t, model.DB.Where("id = ?", policyID).First(&stored).Error)
	assert.False(t, stored.Enabled, "停用要真的落库为 false，不能被 default:true 吃掉")

	// 只改开关：关联必须原样保留，这正是不能用整份 Update 的原因。
	var links int64
	require.NoError(t, model.DB.Model(&model.ModelPolicyModel{}).Where("policy_id = ?", policyID).Count(&links).Error)
	assert.Equal(t, int64(1), links, "切换开关不应丢失模型关联")
}

func TestSetModelPolicyEnabledRejectsMissingPolicy(t *testing.T) {
	setupModelPolicyControllerTest(t)
	params := gin.Params{{Key: "id", Value: "9999"}}
	_, decoded := policyRequest(t, http.MethodPut, "/api/model-policies/9999/enabled", `{"enabled":true}`, params, SetModelPolicyEnabled)
	assert.Equal(t, false, decoded["success"])
	assert.Contains(t, decoded["message"], "not found")
}

// 不存在的记录统一给友好文案：不能把 gorm 的 "record not found" 透给前端。
func TestMissingPolicyMapsToFriendlyMessage(t *testing.T) {
	setupModelPolicyControllerTest(t)
	params := gin.Params{{Key: "id", Value: "9999"}}

	_, deleted := policyRequest(t, http.MethodDelete, "/api/model-policies/9999", "", params, DeleteModelPolicy)
	assert.Equal(t, false, deleted["success"])
	assert.Equal(t, "Model policy not found", deleted["message"])

	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte(validPolicyBody(t, "ghost", seedModelRow(t, "policy-model-a"))), &body))
	body["id"] = 9999
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	_, updated := policyRequest(t, http.MethodPut, "/api/model-policies/", string(payload), nil, UpdateModelPolicy)
	assert.Equal(t, false, updated["success"])
	assert.Equal(t, "Model policy not found", updated["message"])
}

func TestSetModelPolicyEnabledRejectsMissingBody(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedModelRow(t, "policy-model-a")
	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "toggle-body", id), nil, CreateModelPolicy)
	require.Equal(t, true, created["success"])
	policyID := int(created["data"].(map[string]any)["id"].(float64))

	params := gin.Params{{Key: "id", Value: itoa(policyID)}}
	_, decoded := policyRequest(t, http.MethodPut, "/api/model-policies/"+itoa(policyID)+"/enabled", `{}`, params, SetModelPolicyEnabled)
	assert.Equal(t, false, decoded["success"], "缺 enabled 字段应拒绝，不能默认成 true")
}

func TestSetModelPolicyEnabledBumpsSyncTopic(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedModelRow(t, "policy-model-a")
	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "toggle-sync", id), nil, CreateModelPolicy)
	require.Equal(t, true, created["success"])
	policyID := int(created["data"].(map[string]any)["id"].(float64))
	before := countSyncTasks(t)

	params := gin.Params{{Key: "id", Value: itoa(policyID)}}
	_, toggled := policyRequest(t, http.MethodPut, "/api/model-policies/"+itoa(policyID)+"/enabled", `{"enabled":false}`, params, SetModelPolicyEnabled)
	require.Equal(t, true, toggled["success"])
	assert.Equal(t, before+1, countSyncTasks(t), "切换开关要 bump 同步 topic")
}

func countSyncTasks(t *testing.T) int64 {
	t.Helper()
	var count int64
	require.NoError(t, model.DB.Model(&model.SystemTask{}).Where("type = ?", "sync_model_policies").Count(&count).Error)
	return count
}

func itoa(v int) string { return strconv.Itoa(v) }

// ---- 默认策略 ----

func seedDefaultPolicyRow(t *testing.T) int {
	t.Helper()
	p := model.ModelPolicy{
		Name: "默认策略", Description: "兜底", Effect: model.PolicyEffectAllow,
		Enabled: true, TargetAll: true, IsDefault: true,
	}
	require.NoError(t, model.DB.Create(&p).Error)
	return p.Id
}

func TestGetDefaultPolicyReturnsSeeded(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedDefaultPolicyRow(t)

	_, decoded := policyRequest(t, http.MethodGet, "/api/model-policies/default", "", nil, GetDefaultModelPolicy)
	require.Equal(t, true, decoded["success"], "message=%v", decoded["message"])
	data, _ := decoded["data"].(map[string]any)
	require.NotNil(t, data)
	assert.Equal(t, float64(id), data["id"])
	assert.Equal(t, true, data["is_default"])
	assert.Equal(t, true, data["target_all"])
}

func TestUpdateDefaultPolicyChangesScope(t *testing.T) {
	setupModelPolicyControllerTest(t)
	seedDefaultPolicyRow(t)
	modelID := seedModelRow(t, "default-scope-model")

	body, _ := json.Marshal(map[string]any{"mode": "some", "model_ids": []int{modelID}})
	_, updated := policyRequest(t, http.MethodPut, "/api/model-policies/default", string(body), nil, UpdateDefaultModelPolicy)
	require.Equal(t, true, updated["success"], "message=%v", updated["message"])

	_, read := policyRequest(t, http.MethodGet, "/api/model-policies/default", "", nil, GetDefaultModelPolicy)
	data, _ := read["data"].(map[string]any)
	assert.Equal(t, false, data["all_models"], "指定模型模式下 all_models 必须是 false")
	assert.Equal(t, true, data["target_all"], "适用对象恒为全部成员")
	assert.Equal(t, float64(1), data["model_count"])
}

func TestUpdateDefaultPolicyRejectsUnknownModel(t *testing.T) {
	setupModelPolicyControllerTest(t)
	seedDefaultPolicyRow(t)

	body, _ := json.Marshal(map[string]any{"mode": "some", "model_ids": []int{9999}})
	_, decoded := policyRequest(t, http.MethodPut, "/api/model-policies/default", string(body), nil, UpdateDefaultModelPolicy)
	assert.Equal(t, false, decoded["success"], "不存在的模型 id 必须被拒")
}

func TestDeleteDefaultPolicyRejected(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedDefaultPolicyRow(t)

	params := gin.Params{{Key: "id", Value: strconv.Itoa(id)}}
	_, decoded := policyRequest(t, http.MethodDelete, "/api/model-policies/"+strconv.Itoa(id), "", params, DeleteModelPolicy)
	assert.Equal(t, false, decoded["success"])
	assert.Contains(t, decoded["message"], "Default policy")
}

func TestDisableDefaultPolicyRejected(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedDefaultPolicyRow(t)

	params := gin.Params{{Key: "id", Value: strconv.Itoa(id)}}
	_, decoded := policyRequest(t, http.MethodPut, "/api/model-policies/"+strconv.Itoa(id)+"/enabled",
		`{"enabled":false}`, params, SetModelPolicyEnabled)
	assert.Equal(t, false, decoded["success"], "默认策略不可停用")
}

// 通用 PUT 必须拒掉默认策略：它的 target_all / enabled / name 不参与判定，
// 写进去会出现「列表显示已停用、实际仍然生效」的无声不一致。
func TestUpdateDefaultPolicyRejected(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedDefaultPolicyRow(t)
	modelID := seedModelRow(t, "default-put-model")

	body, err := json.Marshal(map[string]any{
		"id": id, "name": "改名后的默认策略", "effect": model.PolicyEffectAllow, "enabled": false,
		"target_all": false, "model_ids": []int{modelID}, "user_ids": []int{1}, "dept_ids": []int{},
	})
	require.NoError(t, err)
	_, decoded := policyRequest(t, http.MethodPut, "/api/model-policies/", string(body), nil, UpdateModelPolicy)
	assert.Equal(t, false, decoded["success"])

	stored, err := model.GetDefaultModelPolicy()
	require.NoError(t, err)
	assert.Equal(t, "默认策略", stored.Name, "默认策略的名字不能被通用 PUT 改掉")
	assert.True(t, stored.Enabled)
	assert.True(t, stored.TargetAll, "target_all 恒为 true")
}

func TestListIncludesDefaultPolicyFirst(t *testing.T) {
	setupModelPolicyControllerTest(t)
	modelID := seedModelRow(t, "list-order-model")
	// 先建自定义策略（id 更小），只有真按 is_default 排才过得了下面这条断言。
	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "normal", modelID), nil, CreateModelPolicy)
	require.Equal(t, true, created["success"])
	seedDefaultPolicyRow(t)

	_, listed := policyRequest(t, http.MethodGet, "/api/model-policies/?p=1&page_size=10", "", nil, ListModelPolicies)
	page, _ := listed["data"].(map[string]any)
	items, _ := page["items"].([]any)
	// 默认策略参与分页且排第一。
	require.Len(t, items, 2, "默认策略 + 1 条自定义")
	assert.Equal(t, float64(2), page["total"])
	assert.Equal(t, "默认策略", items[0].(map[string]any)["name"])
	assert.Equal(t, "normal", items[1].(map[string]any)["name"], "自定义策略在默认策略之后")
}

// 适用对象的人数：勾选的用户 + 勾选部门下的成员，按人去重（交集只算一次）。
func TestListModelPoliciesTargetMemberCountDedupes(t *testing.T) {
	setupModelPolicyControllerTest(t)
	modelID := seedModelRow(t, "dedupe-model")

	deptA := model.Department{Name: "部门A"}
	deptB := model.Department{Name: "部门B"}
	require.NoError(t, model.DB.Create(&deptA).Error)
	require.NoError(t, model.DB.Create(&deptB).Error)

	// 勾选用户 u2 + 部门 A（含 u1 u2）+ 部门 B（含 u3），去重后应为 3 人。
	mkUser := func(id int, name string, deptID int) {
		d := deptID
		require.NoError(t, model.DB.Create(&model.User{
			Id: id, Username: name, DisplayName: name, Password: "password",
			Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default",
			AffCode: "aff" + name, DepartmentId: &d,
		}).Error)
	}
	mkUser(201, "u1", deptA.Id)
	mkUser(202, "u2", deptA.Id)
	mkUser(203, "u3", deptB.Id)

	body := strings.Replace(validPolicyBody(t, "dedupe-policy", modelID), `"target_all":true`, `"target_all":false`, 1)
	body = strings.Replace(body, `"dept_ids":[]`, `"dept_ids":[`+itoa(deptA.Id)+`,`+itoa(deptB.Id)+`]`, 1)
	body = strings.Replace(body, `"user_ids":[]`, `"user_ids":[202]`, 1)
	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", body, nil, CreateModelPolicy)
	require.Equal(t, true, created["success"], "message=%v", created["message"])

	_, listed := policyRequest(t, http.MethodGet, "/api/model-policies/?p=1&page_size=10", "", nil, ListModelPolicies)
	page, _ := listed["data"].(map[string]any)
	items, _ := page["items"].([]any)
	require.Len(t, items, 1)
	row, _ := items[0].(map[string]any)

	assert.Equal(t, float64(1), row["target_user_count"], "直接勾选的用户数")
	assert.Equal(t, float64(2), row["target_dept_count"], "勾选的部门数")
	assert.Equal(t, float64(3), row["target_member_count"], "去重后的受影响人数：u1 u2 u3")
}

// 默认策略的效果必须可配（允许 / 禁止），这是「完整定义基线」的开关。
func TestUpdateDefaultPolicyChangesEffect(t *testing.T) {
	setupModelPolicyControllerTest(t)
	seedDefaultPolicyRow(t)

	body, _ := json.Marshal(map[string]any{"effect": "deny", "mode": "all", "model_ids": []int{}})
	_, updated := policyRequest(t, http.MethodPut, "/api/model-policies/default", string(body), nil, UpdateDefaultModelPolicy)
	require.Equal(t, true, updated["success"], "message=%v", updated["message"])

	_, read := policyRequest(t, http.MethodGet, "/api/model-policies/default", "", nil, GetDefaultModelPolicy)
	data, _ := read["data"].(map[string]any)
	assert.Equal(t, "deny", data["effect"], "默认策略的效果必须能被改成禁止")
}

func TestUpdateDefaultPolicyRejectsUnknownEffect(t *testing.T) {
	setupModelPolicyControllerTest(t)
	seedDefaultPolicyRow(t)

	body, _ := json.Marshal(map[string]any{"effect": "maybe", "mode": "all", "model_ids": []int{}})
	_, decoded := policyRequest(t, http.MethodPut, "/api/model-policies/default", string(body), nil, UpdateDefaultModelPolicy)
	assert.Equal(t, false, decoded["success"], "非法效果必须被拒")
}

// 改效果不能顺带改掉名称、适用对象或启用位 —— 那三项由产品约束固定。
func TestUpdateDefaultPolicyKeepsNameAndTargets(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedDefaultPolicyRow(t)
	modelID := seedModelRow(t, "keep-model")

	body, _ := json.Marshal(map[string]any{"effect": "deny", "mode": "some", "model_ids": []int{modelID}})
	_, _ = policyRequest(t, http.MethodPut, "/api/model-policies/default", string(body), nil, UpdateDefaultModelPolicy)

	var row model.ModelPolicy
	require.NoError(t, model.DB.Where("id = ?", id).First(&row).Error)
	assert.Equal(t, "默认策略", row.Name, "名称不可改")
	assert.True(t, row.TargetAll, "适用对象恒为全部成员")
	assert.True(t, row.Enabled, "不可被停用")
	assert.Equal(t, model.PolicyEffectDeny, row.Effect, "效果按入参写入")
}

// 不传 effect 时按 allow（兼容旧调用方与前端缓存）。
func TestUpdateDefaultPolicyDefaultsEffectToAllow(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedDefaultPolicyRow(t)
	require.NoError(t, model.DB.Model(&model.ModelPolicy{}).Where("id = ?", id).Update("effect", model.PolicyEffectDeny).Error)

	body, _ := json.Marshal(map[string]any{"mode": "all", "model_ids": []int{}})
	_, updated := policyRequest(t, http.MethodPut, "/api/model-policies/default", string(body), nil, UpdateDefaultModelPolicy)
	require.Equal(t, true, updated["success"], "message=%v", updated["message"])

	var row model.ModelPolicy
	require.NoError(t, model.DB.Where("id = ?", id).First(&row).Error)
	assert.Equal(t, model.PolicyEffectAllow, row.Effect, "缺省 effect 按 allow")
}

// 默认策略的描述随效果变化，与原型 defaultPolicy() 同口径。
func TestUpdateDefaultPolicySyncsDescription(t *testing.T) {
	setupModelPolicyControllerTest(t)
	id := seedDefaultPolicyRow(t)

	body, _ := json.Marshal(map[string]any{"effect": "deny", "mode": "all", "model_ids": []int{}})
	_, _ = policyRequest(t, http.MethodPut, "/api/model-policies/default", string(body), nil, UpdateDefaultModelPolicy)

	var row model.ModelPolicy
	require.NoError(t, model.DB.Where("id = ?", id).First(&row).Error)
	assert.Contains(t, row.Description, "禁用", "禁止效果的描述应写明禁用")
}

// 只有默认策略时总数为 1（前端把它拼在第一行，分页按这个总数算）。
func TestListModelPoliciesCountsDefaultOnly(t *testing.T) {
	setupModelPolicyControllerTest(t)
	seedDefaultPolicyRow(t)

	_, listed := policyRequest(t, http.MethodGet, "/api/model-policies/?p=1&page_size=10", "", nil, ListModelPolicies)
	page, _ := listed["data"].(map[string]any)
	assert.Equal(t, float64(1), page["total"])
	items, _ := page["items"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, "默认策略", items[0].(map[string]any)["name"])
}

// 策略变更后不重启网关也要立即生效（快照重建链路）。
func TestPolicyTakesEffectWithoutRestart(t *testing.T) {
	setupModelPolicyControllerTest(t)
	modelID := seedModelRow(t, "live-model")
	// 默认策略要「全部模型」，否则基线是空集，停用禁止策略后仍不可用。
	require.NoError(t, model.DB.Create(&model.ModelPolicy{
		Name: "默认策略", Effect: model.PolicyEffectAllow, Enabled: true,
		TargetAll: true, AllModels: true, IsDefault: true,
	}).Error)
	require.NoError(t, model.InitModelPolicyCache())

	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, "live-deny", modelID), nil, CreateModelPolicy)
	require.Equal(t, true, created["success"], "message=%v", created["message"])

	// 建完立即重建快照（网关由 bumpSyncTopic 触发，测试里显式调）
	require.NoError(t, model.InitModelPolicyCache())
	allowed := model.AllowsModelCached(1, 0, common.RoleCommonUser, "live-model")
	assert.False(t, allowed, "新建的禁止策略应立即生效")

	// 停用后立即恢复
	policyID := int(created["data"].(map[string]any)["id"].(float64))
	params := gin.Params{{Key: "id", Value: strconv.Itoa(policyID)}}
	_, toggled := policyRequest(t, http.MethodPut, "/api/model-policies/"+strconv.Itoa(policyID)+"/enabled",
		`{"enabled":false}`, params, SetModelPolicyEnabled)
	require.Equal(t, true, toggled["success"])

	require.NoError(t, model.InitModelPolicyCache())
	allowed = model.AllowsModelCached(1, 0, common.RoleCommonUser, "live-model")
	assert.True(t, allowed, "停用后应立即恢复可用")
}

// 新建时 enabled=false 必须真的落库：字段带 default:true，Create 会跳过零值。
func TestCreateModelPolicyPersistsDisabled(t *testing.T) {
	setupModelPolicyControllerTest(t)
	modelID := seedModelRow(t, "disabled-create-model")

	body := strings.Replace(validPolicyBody(t, "born-disabled", modelID), `"enabled":true`, `"enabled":false`, 1)
	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", body, nil, CreateModelPolicy)
	require.Equal(t, true, created["success"], "message=%v", created["message"])

	var row model.ModelPolicy
	require.NoError(t, model.DB.Where("name = ?", "born-disabled").First(&row).Error)
	assert.False(t, row.Enabled, "新建时 enabled=false 必须落库")
}

// 更新请求省略 enabled 时必须保留库里的值：停用的策略不能被一次编辑静默启用。
func TestUpdateModelPolicyKeepsDisabledWhenEnabledOmitted(t *testing.T) {
	setupModelPolicyControllerTest(t)
	modelID := seedModelRow(t, "keep-disabled-model")

	body := strings.Replace(validPolicyBody(t, "stays-disabled", modelID), `"enabled":true`, `"enabled":false`, 1)
	_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", body, nil, CreateModelPolicy)
	require.Equal(t, true, created["success"], "message=%v", created["message"])

	var row model.ModelPolicy
	require.NoError(t, model.DB.Where("name = ?", "stays-disabled").First(&row).Error)
	require.False(t, row.Enabled)

	update, err := json.Marshal(map[string]any{
		"id": row.Id, "name": "stays-disabled-renamed", "description": "",
		"effect": model.PolicyEffectDeny, "target_all": true, "model_ids": []int{modelID},
		"user_ids": []int{}, "dept_ids": []int{},
	})
	require.NoError(t, err)
	_, updated := policyRequest(t, http.MethodPut, "/api/model-policies/", string(update), nil, UpdateModelPolicy)
	require.Equal(t, true, updated["success"], "message=%v", updated["message"])

	var after model.ModelPolicy
	require.NoError(t, model.DB.Where("id = ?", row.Id).First(&after).Error)
	assert.Equal(t, "stays-disabled-renamed", after.Name)
	assert.False(t, after.Enabled, "省略 enabled 的 PUT 不能重新启用")
}

// 默认策略（全部成员）的 target_member_count 要是真实的平台成员数，不是 0。
func TestDefaultPolicyReportsAllMemberCount(t *testing.T) {
	setupModelPolicyControllerTest(t)
	seedDefaultPolicyRow(t)
	// 清掉 setupSecurityEnrollmentTest 可能留下的用户，让「成员数」只由本用例决定。
	require.NoError(t, model.DB.Exec("DELETE FROM users").Error)
	// 造 3 个普通成员 + 1 个超级管理员 + 1 个系统管理员（两者都不进策略，不该计入）
	for _, u := range []model.User{
		{Id: 301, Username: "m1", Password: "password", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "m1a"},
		{Id: 302, Username: "m2", Password: "password", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "m2a"},
		{Id: 303, Username: "m3", Password: "password", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "m3a"},
		{Id: 304, Username: "sys", Password: "password", Role: common.RoleSystemUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "sysa"},
		{Id: 305, Username: "root", Password: "password", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "roota"},
	} {
		require.NoError(t, model.DB.Create(&u).Error)
	}

	_, read := policyRequest(t, http.MethodGet, "/api/model-policies/default", "", nil, GetDefaultModelPolicy)
	data, _ := read["data"].(map[string]any)
	assert.Equal(t, true, data["target_all"])
	assert.Equal(t, float64(3), data["target_member_count"], "全部成员数应排除超级管理员及以上")
}

// 超级管理员及以上的 target 是历史脏数据：判定层（compileCustomPolicies）不认，
// 展示层也不能把它算进适用对象与受影响人数。
func TestListModelPoliciesHidesSystemAdminTarget(t *testing.T) {
	setupModelPolicyControllerTest(t)
	modelID := seedModelRow(t, "sysadmin-target-model")
	require.NoError(t, model.DB.Exec("DELETE FROM users").Error)
	for _, u := range []model.User{
		{Id: 401, Username: "sysuser", Password: "password", Role: common.RoleSystemUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "sys4"},
		{Id: 402, Username: "rootuser", Password: "password", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "root4"},
	} {
		require.NoError(t, model.DB.Create(&u).Error)
	}

	require.NoError(t, model.DB.Create(&model.ModelPolicy{
		Name: "带管理员的历史策略", Effect: model.PolicyEffectDeny, Enabled: true, TargetAll: false,
	}).Error)
	var policy model.ModelPolicy
	require.NoError(t, model.DB.Where("name = ?", "带管理员的历史策略").First(&policy).Error)
	require.NoError(t, model.DB.Create(&model.ModelPolicyModel{PolicyId: policy.Id, ModelId: modelID}).Error)
	for _, uid := range []int{401, 402} {
		require.NoError(t, model.DB.Create(&model.ModelPolicyTarget{
			PolicyId: policy.Id, SubjectType: model.PolicySubjectUser, SubjectId: uid,
		}).Error)
	}

	_, listed := policyRequest(t, http.MethodGet, "/api/model-policies/?p=1&page_size=10", "", nil, ListModelPolicies)
	require.Equal(t, true, listed["success"], "message=%v", listed["message"])
	data, _ := listed["data"].(map[string]any)
	items, _ := data["items"].([]any)
	require.Len(t, items, 1)
	item, _ := items[0].(map[string]any)
	assert.Equal(t, float64(0), item["target_user_count"], "超级管理员及以上不是策略适用对象")
	assert.Equal(t, float64(0), item["target_member_count"])
}

// 默认策略永远第一；其余按最新在前（新建的排最上面）。
func TestListModelPoliciesNewestFirst(t *testing.T) {
	setupModelPolicyControllerTest(t)
	seedDefaultPolicyRow(t)
	modelID := seedModelRow(t, "order-model")

	var ids []float64
	for _, name := range []string{"最早建的", "中间建的", "最新建的"} {
		_, created := policyRequest(t, http.MethodPost, "/api/model-policies/", validPolicyBody(t, name, modelID), nil, CreateModelPolicy)
		require.Equal(t, true, created["success"], "message=%v", created["message"])
		ids = append(ids, created["data"].(map[string]any)["id"].(float64))
	}

	_, listed := policyRequest(t, http.MethodGet, "/api/model-policies/?p=1&page_size=10", "", nil, ListModelPolicies)
	page, _ := listed["data"].(map[string]any)
	items, _ := page["items"].([]any)
	require.Len(t, items, 4)

	names := make([]string, 0, len(items))
	for _, it := range items {
		names = append(names, it.(map[string]any)["name"].(string))
	}
	assert.Equal(t, []string{"默认策略", "最新建的", "中间建的", "最早建的"}, names,
		"默认策略固定第一，其余最新在前")
}
