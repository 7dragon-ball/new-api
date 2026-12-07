package controller

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 模型策略管理接口。
// 网关不下发展示文案（“全部成员”之类由前端 i18n 组装），只返回计数与展开后的对象；
// 写入在 model 层事务里完成，这里只做解码、校验与错误映射。

// policyRequestBody 是新建/更新的 JSON 载荷。
type policyRequestBody struct {
	Id          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Effect      string `json:"effect"`
	Enabled     *bool  `json:"enabled"`
	TargetAll   bool   `json:"target_all"`
	AllModels   bool   `json:"all_models"`
	ModelIds    []int  `json:"model_ids"`
	UserIds     []int  `json:"user_ids"`
	DeptIds     []int  `json:"dept_ids"`
}

// policyViewModel 是列表与详情共用的响应形状。
type policyViewModel struct {
	Id              int    `json:"id"`
	Name            string `json:"name"`
	Description     string `json:"description"`
	Effect          string `json:"effect"`
	Enabled         bool   `json:"enabled"`
	TargetAll       bool   `json:"target_all"`
	AllModels       bool   `json:"all_models"`
	IsDefault       bool   `json:"is_default"`
	ModelCount      int    `json:"model_count"`
	TargetUserCount int    `json:"target_user_count"`
	TargetDeptCount int    `json:"target_dept_count"`
	// 去重后的受影响人数：勾选的用户 ∪ 勾选部门下的成员（交集只算一次）。
	TargetMemberCount int               `json:"target_member_count"`
	Models            []policyModelRef  `json:"models"`
	Targets           []policyTargetRef `json:"targets"`
	CreatedAt         int64             `json:"created_at"`
	UpdatedAt         int64             `json:"updated_at"`
	CreatedByName     string            `json:"created_by_name"`
	UpdatedByName     string            `json:"updated_by_name"`
}

type policyModelRef struct {
	Id        int    `json:"id"`
	ModelName string `json:"model_name"`
	Status    int    `json:"status"`
}

type policyTargetRef struct {
	Type string `json:"type"`
	Id   int    `json:"id"`
	Name string `json:"name"`
}

// ListModelPolicies GET /api/model-policies/?p=&page_size=&keyword=&enabled=
func ListModelPolicies(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	if pageInfo.GetPage() < 1 || pageInfo.GetPageSize() < 1 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	query := model.DB.Model(&model.ModelPolicy{})
	if keyword := strings.TrimSpace(c.Query("keyword")); keyword != "" {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(keyword)
		query = query.Where(`name LIKE ? ESCAPE '\'`, "%"+escaped+"%")
	}
	switch c.Query("enabled") {
	case "enabled":
		query = query.Where("enabled = ?", true)
	case "disabled":
		query = query.Where("enabled = ?", false)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}

	var policies []model.ModelPolicy
	// 默认策略永远第一；其余按最新在前（id 降序）。
	if err := query.Order("is_default DESC, id DESC").Offset(pageInfo.GetStartIdx()).Limit(pageInfo.GetPageSize()).Find(&policies).Error; err != nil {
		common.ApiError(c, err)
		return
	}

	ids := make([]int, 0, len(policies))
	for _, p := range policies {
		ids = append(ids, p.Id)
	}
	views, err := buildPolicyViews(policies, ids)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(views)
	common.ApiSuccess(c, pageInfo)
}

// GetModelPolicy GET /api/model-policies/:id
func GetModelPolicy(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var policy model.ModelPolicy
	if err := model.DB.Where("id = ?", id).First(&policy).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Model policy not found")
			return
		}
		common.ApiError(c, err)
		return
	}
	views, err := buildPolicyViews([]model.ModelPolicy{policy}, []int{policy.Id})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, views[0])
}

// CreateModelPolicy POST /api/model-policies/
func CreateModelPolicy(c *gin.Context) {
	var body policyRequestBody
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	id, err := savePolicyFromBody(c, body, 0)
	if err != nil {
		return
	}
	common.ApiSuccess(c, gin.H{"id": id})
}

// UpdateModelPolicy PUT /api/model-policies/
func UpdateModelPolicy(c *gin.Context) {
	var body policyRequestBody
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if body.Id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if _, err := savePolicyFromBody(c, body, body.Id); err != nil {
		return
	}
	common.ApiSuccess(c, gin.H{"id": body.Id})
}

// DeleteModelPolicy DELETE /api/model-policies/:id
func DeleteModelPolicy(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := model.DeleteModelPolicy(id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Model policy not found")
			return
		}
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "model_policy.delete", map[string]any{"id": id})
	common.ApiSuccess(c, nil)
}

// SetModelPolicyEnabled PUT /api/model-policies/:id/enabled
// 只切换启用状态，避免列表行内开关整份回写丢关联。
func SetModelPolicyEnabled(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil || body.Enabled == nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := model.SetModelPolicyEnabled(id, *body.Enabled, c.GetInt("id")); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Model policy not found")
			return
		}
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "model_policy.toggle", map[string]any{"id": id, "enabled": *body.Enabled})
	common.ApiSuccess(c, nil)
}

// GetDefaultModelPolicy GET /api/model-policies/default
func GetDefaultModelPolicy(c *gin.Context) {
	policy, err := model.GetDefaultModelPolicy()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Default policy not found")
			return
		}
		common.ApiError(c, err)
		return
	}
	views, err := buildPolicyViews([]model.ModelPolicy{*policy}, []int{policy.Id})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, views[0])
}

// UpdateDefaultModelPolicy PUT /api/model-policies/default
// 只接受效果与模型范围：mode = all / some，some 时带 model_ids。
func UpdateDefaultModelPolicy(c *gin.Context) {
	var body struct {
		Effect   string `json:"effect"`
		Mode     string `json:"mode"`
		ModelIds []int  `json:"model_ids"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// 缺省 effect 按 allow：兼容还没升级的前端与旧调用方。
	effect := body.Effect
	if effect == "" {
		effect = model.PolicyEffectAllow
	}
	if err := model.SaveDefaultModelPolicy(effect, body.Mode, body.ModelIds, c.GetInt("id")); err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "model_policy.update_default", map[string]any{
		"effect": effect, "mode": body.Mode, "model_count": len(body.ModelIds),
	})
	common.ApiSuccess(c, nil)
}

// ModelPolicyOptions GET /api/model-policies/model-options
// 只列精确行（name_rule = 0 且未软删），策略不认规则行。
func ModelPolicyOptions(c *gin.Context) {
	var rows []model.Model
	if err := model.DB.
		Select("id", "model_name", "status").
		Where("name_rule = ?", model.NameRuleExact).
		Order("id").
		Find(&rows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	options := make([]policyModelRef, 0, len(rows))
	for _, row := range rows {
		options = append(options, policyModelRef{Id: row.Id, ModelName: row.ModelName, Status: row.Status})
	}
	common.ApiSuccess(c, options)
}

// savePolicyFromBody 把请求体转成 model 层入参、校验适用对象并写库。
// 出错时已写响应，返回 err 让调用方直接 return。
func savePolicyFromBody(c *gin.Context, body policyRequestBody, id int) (int, error) {
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	input := model.ModelPolicyInput{
		Id:          id,
		Name:        body.Name,
		Description: body.Description,
		Effect:      body.Effect,
		Enabled:     enabled,
		TargetAll:   body.TargetAll,
		AllModels:   body.AllModels,
		ModelIds:    body.ModelIds,
		UserIds:     body.UserIds,
		DeptIds:     body.DeptIds,
	}
	// 字段校验在 SaveModelPolicy 里（事务前先校验），不在这里再跑一遍。
	if err := model.ValidatePolicySubjects(input.UserIds, input.DeptIds); err != nil {
		common.ApiError(c, err)
		return 0, err
	}
	newId, err := model.SaveModelPolicy(input, c.GetInt("id"))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Model policy not found")
			return 0, err
		}
		if isDuplicateKey(err) {
			common.ApiErrorT(c, "Policy name already exists")
			return 0, err
		}
		common.ApiError(c, err)
		return 0, err
	}
	action := "model_policy.create"
	if id != 0 {
		action = "model_policy.update"
	}
	// 审计记库里实际写入的名字（模型层会去首尾空白）。
	recordManageAudit(c, action, map[string]any{"id": newId, "name": strings.TrimSpace(body.Name)})
	return newId, nil
}

// buildPolicyViews 批量补齐 models / targets / 操作人名字，避免逐行查库。
func buildPolicyViews(policies []model.ModelPolicy, ids []int) ([]policyViewModel, error) {
	if len(policies) == 0 {
		return []policyViewModel{}, nil
	}

	var links []model.ModelPolicyModel
	if err := model.DB.Where("policy_id IN ?", ids).Find(&links).Error; err != nil {
		return nil, err
	}
	modelIds := make([]int, 0, len(links))
	for _, l := range links {
		modelIds = append(modelIds, l.ModelId)
	}
	modelByID := make(map[int]policyModelRef, len(modelIds))
	if len(modelIds) > 0 {
		var rows []model.Model
		if err := model.DB.Select("id", "model_name", "status").Where("id IN ?", modelIds).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			modelByID[row.Id] = policyModelRef{Id: row.Id, ModelName: row.ModelName, Status: row.Status}
		}
	}

	var rawTargets []model.ModelPolicyTarget
	if err := model.DB.Where("policy_id IN ?", ids).Find(&rawTargets).Error; err != nil {
		return nil, err
	}
	var userIds, deptIds []int
	for _, t := range rawTargets {
		switch t.SubjectType {
		case model.PolicySubjectUser:
			userIds = append(userIds, t.SubjectId)
		case model.PolicySubjectDept:
			deptIds = append(deptIds, t.SubjectId)
		}
	}
	userByID := make(map[int]string, len(userIds))
	if len(userIds) > 0 {
		var rows []model.User
		// 系统管理员不进策略，历史数据里即使有也不展示，与 compileCustomPolicies 同口径。
		if err := model.DB.Select("id", "username").Where("id IN ? AND role < ?", userIds, common.RoleSystemUser).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			userByID[row.Id] = row.Username
		}
	}
	// 「全部成员」策略（默认策略）要显示真实人数，一次查出来即可；
	// 当页没有这类策略时不必 COUNT 全表用户。
	var allMemberCount int64
	if slices.ContainsFunc(policies, func(p model.ModelPolicy) bool { return p.TargetAll }) {
		if err := model.DB.Model(&model.User{}).Where("role < ?", common.RoleSystemUser).Count(&allMemberCount).Error; err != nil {
			return nil, err
		}
	}

	// 部门 → 成员 id，用于算去重后的受影响人数。
	deptMembers := make(map[int][]int, len(deptIds))
	if len(deptIds) > 0 {
		var rows []model.User
		if err := model.DB.Select("id", "department_id").Where("department_id IN ? AND role < ?", deptIds, common.RoleSystemUser).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.DepartmentId == nil {
				continue
			}
			deptMembers[*row.DepartmentId] = append(deptMembers[*row.DepartmentId], row.Id)
		}
	}

	deptByID := make(map[int]string, len(deptIds))
	if len(deptIds) > 0 {
		var rows []model.Department
		if err := model.DB.Select("id", "name").Where("id IN ?", deptIds).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			deptByID[row.Id] = row.Name
		}
	}

	operatorIds := make([]int, 0, len(policies)*2)
	for _, p := range policies {
		operatorIds = append(operatorIds, p.CreatedBy, p.UpdatedBy)
	}
	operatorName := make(map[int]string, len(operatorIds))
	if len(operatorIds) > 0 {
		var rows []model.User
		if err := model.DB.Select("id", "username").Where("id IN ?", operatorIds).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			operatorName[row.Id] = row.Username
		}
	}

	views := make([]policyViewModel, 0, len(policies))
	for _, p := range policies {
		view := policyViewModel{
			Id:            p.Id,
			Name:          p.Name,
			Description:   p.Description,
			Effect:        p.Effect,
			Enabled:       p.Enabled,
			TargetAll:     p.TargetAll,
			AllModels:     p.AllModels,
			IsDefault:     p.IsDefault,
			CreatedAt:     p.CreatedAt,
			UpdatedAt:     p.UpdatedAt,
			CreatedByName: operatorName[p.CreatedBy],
			UpdatedByName: operatorName[p.UpdatedBy],
			Models:        []policyModelRef{},
			Targets:       []policyTargetRef{},
		}
		seenModel := map[int]struct{}{}
		for _, l := range links {
			if l.PolicyId != p.Id {
				continue
			}
			ref, ok := modelByID[l.ModelId]
			if !ok {
				// 模型被删：展示层剔除，不主动清关联。
				continue
			}
			if _, dup := seenModel[ref.Id]; dup {
				continue
			}
			seenModel[ref.Id] = struct{}{}
			view.Models = append(view.Models, ref)
		}
		view.ModelCount = len(view.Models)

		for _, t := range rawTargets {
			if t.PolicyId != p.Id {
				continue
			}
			switch t.SubjectType {
			case model.PolicySubjectUser:
				name, ok := userByID[t.SubjectId]
				if !ok {
					continue
				}
				view.Targets = append(view.Targets, policyTargetRef{Type: "user", Id: t.SubjectId, Name: name})
				view.TargetUserCount++
			case model.PolicySubjectDept:
				name, ok := deptByID[t.SubjectId]
				if !ok {
					continue
				}
				view.Targets = append(view.Targets, policyTargetRef{Type: "dept", Id: t.SubjectId, Name: name})
				view.TargetDeptCount++
			}
		}
		// 受影响人数：直接勾选的用户 ∪ 各部门成员，按 user id 去重。
		if view.TargetAll {
			// 全部成员 = 平台上所有非系统管理员（系统管理员不进策略）。
			view.TargetMemberCount = int(allMemberCount)
		} else {
			seen := make(map[int]struct{}, len(view.Targets))
			for _, tgt := range view.Targets {
				if tgt.Type == "user" {
					seen[tgt.Id] = struct{}{}
					continue
				}
				for _, uid := range deptMembers[tgt.Id] {
					seen[uid] = struct{}{}
				}
			}
			view.TargetMemberCount = len(seen)
		}

		views = append(views, view)
	}
	return views, nil
}
