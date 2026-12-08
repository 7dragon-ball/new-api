package model

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// 模型策略：按用户 / 部门 / 全部成员控制平台模型的可见与可用。
//
// 判定只有这一份实现，四个出口（Distribute 拦截、/api/pricing、/v1/models、
// /api/user/models）共用，避免「广场看得见、一调就 403」的口径分叉。
//
// 超级管理员（100）与系统管理员（1000）不受策略管控：平台模型对他们全局可用，
// 他们也不可作为策略的适用对象（见 allows / FilterModelsCached / ValidatePolicySubjects）。
//
// 可用范围 = 默认策略范围 + 命中的允许策略（并集） − 命中的禁止策略；
// 同一模型被允许与禁止同时命中时禁止优先，都没命中则回落默认策略。
//
// 默认策略是 is_default = true 的唯一一行，只允许经 SaveDefaultModelPolicy 改效果与
// 模型范围（通用写入路径拒绝它）。
//
// 范围只认 models 表里 name_rule = 0 且未软删的行：未建档的上游模型名不可用，只被
// 规则行（前缀/后缀/包含）覆盖的模型名同样不可用——产品里没有配置 name_rule 的入口，
// 需要供给这类模型时补一条精确行。取舍登记在 fork/README.md。
//
// 快照尚未发布时（启动期 DB 不可用）判定一律放行：限制是尽力而为，不把库故障当用户
// 违规。默认策略缺行则相反，fail-closed。

const (
	// PolicyEffectAllow 所选模型只对适用对象可用；PolicyEffectDeny 只对适用对象禁用。
	PolicyEffectAllow = "allow"
	PolicyEffectDeny  = "deny"

	// model_policy_targets.subject_type 的取值。
	PolicySubjectUser = "user"
	PolicySubjectDept = "dept"
)

// ModelPolicy 一条模型策略。物理删除，删策略即彻底移除。
type ModelPolicy struct {
	Id          int    `json:"id"`
	Name        string `json:"name" gorm:"type:varchar(30);not null;uniqueIndex:uk_model_policy_name"`
	Description string `json:"description" gorm:"type:varchar(80);not null;default:''"`
	Effect      string `json:"effect" gorm:"type:varchar(16);not null"`
	// 四个布尔字段刻意不带 `default:` tag：建表由 goose 迁移负责，而布尔默认值会让
	// GORM 把 false 当零值跳过，新建「停用」策略要额外补一次 UPDATE 才落得下去。
	Enabled   bool `json:"enabled" gorm:"not null"`
	TargetAll bool `json:"target_all" gorm:"not null"`
	// 默认策略标记：全局只有一行，不可删、不可停用；效果与模型范围可配。
	IsDefault bool `json:"is_default" gorm:"not null"`
	// 模型范围「全部模型」：动态包含 models 表全部精确行，与关联行取并集。
	AllModels bool  `json:"all_models" gorm:"not null"`
	CreatedBy int   `json:"created_by" gorm:"not null;default:0"`
	UpdatedBy int   `json:"updated_by" gorm:"not null;default:0"`
	CreatedAt int64 `json:"created_at" gorm:"bigint;not null;default:0"`
	UpdatedAt int64 `json:"updated_at" gorm:"bigint;not null;default:0"`
}

func (ModelPolicy) TableName() string { return "model_policies" }

// ModelPolicyModel 策略 → 平台模型行的关联，只允许精确行（name_rule = 0）。
type ModelPolicyModel struct {
	PolicyId int `json:"policy_id" gorm:"primaryKey"`
	ModelId  int `json:"model_id" gorm:"primaryKey"`
}

func (ModelPolicyModel) TableName() string { return "model_policy_models" }

// ModelPolicyTarget 策略 → 适用对象（用户 / 部门）的关联。不建外键，
// 对象删除后由编译期剔除。
type ModelPolicyTarget struct {
	PolicyId    int    `json:"policy_id" gorm:"primaryKey"`
	SubjectType string `json:"subject_type" gorm:"type:varchar(8);primaryKey"`
	SubjectId   int    `json:"subject_id" gorm:"primaryKey"`
}

func (ModelPolicyTarget) TableName() string { return "model_policy_targets" }

// compiledModelPolicy 是快照里的一条策略，目标与模型集合都在编译期解析掉：
// 已删用户/部门不进目标，规则行不进模型集合。
type compiledModelPolicy struct {
	Deny      bool
	TargetAll bool
	UserIDs   map[int]struct{}
	DeptIDs   map[int]struct{}
	Models    map[string]struct{}
	// AllModels 为真表示动态包含「全部模型」的范围（abilities 在供 ∪ models 精确行，
	// 含之后新增的），与 Models 取并集。
	AllModels bool
}

// covers 判断该策略是否覆盖某个具体模型名。
func (p *compiledModelPolicy) covers(modelName string, catalogAll map[string]struct{}) bool {
	if _, ok := p.Models[modelName]; ok {
		return true
	}
	if p.AllModels {
		_, ok := catalogAll[modelName]
		return ok
	}
	return false
}

func (p *compiledModelPolicy) matchesTarget(userId, departmentId int) bool {
	if p.TargetAll {
		return true
	}
	if _, ok := p.UserIDs[userId]; ok {
		return true
	}
	if departmentId != 0 {
		if _, ok := p.DeptIDs[departmentId]; ok {
			return true
		}
	}
	return false
}

type modelPolicySnapshot struct {
	policies      []compiledModelPolicy
	defaultModels map[string]struct{} // 默认策略范围的精确模型名集合
	catalogAll    map[string]struct{} // 「全部模型」的范围：abilities 在供 ∪ models 精确行
	// 默认策略的效果：allow 时范围内可用、范围外禁止，deny 时相反。
	defaultDeny bool
}

// defaultAllows 只看集合。默认策略选「全部模型」时编译期把整个范围
// （abilities 在供 ∪ models 精确行）塞进 defaultModels，判定不做「全部」快路径。
func (s *modelPolicySnapshot) defaultAllows(modelName string) bool {
	_, ok := s.defaultModels[modelName]
	return ok
}

// allows 是全部判定的唯一实现，语义见文件头。
func (s *modelPolicySnapshot) allows(userId, departmentId, role int, modelName string) bool {
	if role >= common.RoleRootUser {
		return true
	}
	denied, granted := false, false
	for i := range s.policies {
		p := &s.policies[i]
		if !p.covers(modelName, s.catalogAll) {
			continue
		}
		if p.Deny {
			if p.matchesTarget(userId, departmentId) {
				denied = true
			}
			continue
		}
		if p.matchesTarget(userId, departmentId) {
			granted = true
		}
	}
	if denied {
		return false
	}
	if granted {
		return true
	}
	// 没被任何自定义策略命中：由默认策略定义基线。
	inScope := s.defaultAllows(modelName)
	if s.defaultDeny {
		return !inScope
	}
	return inScope
}

// ResetModelPolicyCacheForTest 清空快照，供测试在用例间隔离策略状态。
// 生产不调用：线上换策略走 InitModelPolicyCache。
func ResetModelPolicyCacheForTest() {
	modelPolicySnapshotPtr.Store(nil)
}

var (
	modelPolicySnapshotPtr atomic.Pointer[modelPolicySnapshot]
	modelPolicyReloadMu    sync.Mutex
)

// InitModelPolicyCache 重建并发布策略快照。失败时不发布新快照，
// 上一份继续生效，而不是把所有模型判成不可用。
func InitModelPolicyCache() error {
	if DB == nil {
		return errors.New("database is not initialized")
	}
	modelPolicyReloadMu.Lock()
	defer modelPolicyReloadMu.Unlock()

	var defaults []ModelPolicy
	if err := DB.Where("is_default = ?", true).Limit(1).Find(&defaults).Error; err != nil {
		return err
	}
	if len(defaults) == 0 {
		// 缺默认策略时 fail-closed：退化成全开放会让收紧配置静默失效。
		common.SysError("model policy: no default policy found, default scope is empty")
	}

	// 自定义策略的「全部模型」与默认策略的「全部模型」吃同一份范围清单。
	catalogAll, err := loadPolicyCatalog()
	if err != nil {
		return err
	}
	defaultModels, defaultDeny, err := compileDefaultScope(defaults, catalogAll)
	if err != nil {
		return err
	}

	var policies []ModelPolicy
	if err := DB.Where("enabled = ? AND is_default = ?", true, false).Order("id").Find(&policies).Error; err != nil {
		return err
	}

	compiled, err := compileCustomPolicies(policies)
	if err != nil {
		return err
	}

	modelPolicySnapshotPtr.Store(&modelPolicySnapshot{
		policies:      compiled,
		defaultModels: defaultModels,
		catalogAll:    catalogAll,
		defaultDeny:   defaultDeny,
	})
	return nil
}

// compileDefaultScope 把默认策略编译成精确模型名集合。
// 不看 status，下架由 IsModelRetiredCached 单独拦。
func compileDefaultScope(defaults []ModelPolicy, catalogAll map[string]struct{}) (map[string]struct{}, bool, error) {
	scope := make(map[string]struct{})
	if len(defaults) == 0 {
		return scope, false, nil
	}
	policy := defaults[0]
	deny := policy.Effect == PolicyEffectDeny

	if policy.AllModels {
		for name := range catalogAll {
			scope[name] = struct{}{}
		}
		return scope, deny, nil
	}

	var links []ModelPolicyModel
	if err := DB.Where("policy_id = ?", policy.Id).Find(&links).Error; err != nil {
		return nil, false, err
	}
	if len(links) == 0 {
		return scope, deny, nil
	}
	ids := make([]int, 0, len(links))
	for _, l := range links {
		ids = append(ids, l.ModelId)
	}
	var rows []Model
	if err := DB.Select("id", "model_name").Where("id IN ? AND name_rule = ?", ids, NameRuleExact).Find(&rows).Error; err != nil {
		return nil, false, err
	}
	for _, row := range rows {
		scope[row.ModelName] = struct{}{}
	}
	return scope, deny, nil
}

// compileCustomPolicies 编译自定义策略：解析目标与精确模型名。
func compileCustomPolicies(policies []ModelPolicy) ([]compiledModelPolicy, error) {
	if len(policies) == 0 {
		return nil, nil
	}
	ids := make([]int, 0, len(policies))
	for _, p := range policies {
		ids = append(ids, p.Id)
	}

	var targets []ModelPolicyTarget
	if err := DB.Where("policy_id IN ?", ids).Find(&targets).Error; err != nil {
		return nil, err
	}
	var links []ModelPolicyModel
	if err := DB.Where("policy_id IN ?", ids).Find(&links).Error; err != nil {
		return nil, err
	}

	// 只保留仍存在的用户（未软删、非超级管理员及以上）与部门。
	userIDs := make(map[int]struct{})
	deptIDs := make(map[int]struct{})
	var subjectUsers []int
	var subjectDepts []int
	for _, t := range targets {
		if t.SubjectType == PolicySubjectUser {
			subjectUsers = append(subjectUsers, t.SubjectId)
		} else if t.SubjectType == PolicySubjectDept {
			subjectDepts = append(subjectDepts, t.SubjectId)
		}
	}
	if len(subjectUsers) > 0 {
		var rows []User
		if err := DB.Select("id", "role").Where("id IN ? AND role < ?", subjectUsers, common.RoleRootUser).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, u := range rows {
			userIDs[u.Id] = struct{}{}
		}
	}
	if len(subjectDepts) > 0 {
		var rows []Department
		if err := DB.Select("id").Where("id IN ?", subjectDepts).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, d := range rows {
			deptIDs[d.Id] = struct{}{}
		}
	}

	modelIDs := make([]int, 0, len(links))
	for _, l := range links {
		modelIDs = append(modelIDs, l.ModelId)
	}
	modelNames := make(map[int]string, len(modelIDs))
	if len(modelIDs) > 0 {
		var rows []Model
		if err := DB.Select("id", "model_name", "name_rule").Where("id IN ? AND name_rule = ?", modelIDs, NameRuleExact).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, m := range rows {
			modelNames[m.Id] = m.ModelName
		}
	}

	byID := make(map[int]*compiledModelPolicy, len(policies))
	order := make([]int, 0, len(policies))
	for _, p := range policies {
		byID[p.Id] = &compiledModelPolicy{
			Deny:      p.Effect == PolicyEffectDeny,
			TargetAll: p.TargetAll,
			AllModels: p.AllModels,
			UserIDs:   make(map[int]struct{}),
			DeptIDs:   make(map[int]struct{}),
			Models:    make(map[string]struct{}),
		}
		order = append(order, p.Id)
	}
	for _, t := range targets {
		p, ok := byID[t.PolicyId]
		if !ok {
			continue
		}
		switch t.SubjectType {
		case PolicySubjectUser:
			if _, exists := userIDs[t.SubjectId]; exists {
				p.UserIDs[t.SubjectId] = struct{}{}
			}
		case PolicySubjectDept:
			if _, exists := deptIDs[t.SubjectId]; exists {
				p.DeptIDs[t.SubjectId] = struct{}{}
			}
		}
	}
	for _, l := range links {
		p, ok := byID[l.PolicyId]
		if !ok {
			continue
		}
		if name, exists := modelNames[l.ModelId]; exists {
			p.Models[name] = struct{}{}
		}
	}

	compiled := make([]compiledModelPolicy, 0, len(order))
	for _, id := range order {
		p := byID[id]
		// 模型集合为空、或适用对象全被删的策略不影响判定，跳过。
		if len(p.Models) == 0 && !p.AllModels {
			continue
		}
		if !p.TargetAll && len(p.UserIDs) == 0 && len(p.DeptIDs) == 0 {
			continue
		}
		compiled = append(compiled, *p)
	}
	return compiled, nil
}

// AllowsModelCached 判定用户能否使用某个具体模型名。
// 快照未发布时（启动期 DB 不可用）放行全部：限制是尽力而为，不把库故障当用户违规。
func AllowsModelCached(userId, departmentId, role int, modelName string) bool {
	snapshot := modelPolicySnapshotPtr.Load()
	if snapshot == nil {
		return true
	}
	return snapshot.allows(userId, departmentId, role, modelName)
}

// FilterModelsCached 按允许集合过滤一批模型名，保持入参顺序。快照未发布时原样返回。
// 角色豁免不在这里另判一份：走 allows，否则阈值会有两处副本。
func FilterModelsCached(userId, departmentId, role int, names []string) []string {
	snapshot := modelPolicySnapshotPtr.Load()
	if snapshot == nil {
		return names
	}
	kept := make([]string, 0, len(names))
	for _, name := range names {
		if snapshot.allows(userId, departmentId, role, name) {
			kept = append(kept, name)
		}
	}
	return kept
}

// ModelPolicyInput 管理接口的写入载荷（id == 0 为新建）。
type ModelPolicyInput struct {
	Id          int
	Name        string
	Description string
	Effect      string
	// Enabled 为 nil 表示请求体没带这个字段：新建按 true（开箱可用），更新保留
	// 库中现值——省略字段不能把一条停用的策略静默启用。
	Enabled   *bool
	TargetAll bool
	AllModels bool
	ModelIds  []int
	UserIds   []int
	DeptIds   []int
}

// ValidateModelPolicyInput 校验除「名称唯一性」之外的字段；重名由写库时的唯一索引裁决。
func ValidateModelPolicyInput(in *ModelPolicyInput) error {
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n < 1 || n > 30 {
		return errors.New("Model policy name must be 1-30 characters")
	}
	if utf8.RuneCountInString(in.Description) > 80 {
		return errors.New("Model policy description must be at most 80 characters")
	}
	if in.Effect != PolicyEffectAllow && in.Effect != PolicyEffectDeny {
		return errors.New("Invalid model policy effect")
	}
	if !in.AllModels && len(in.ModelIds) == 0 {
		return errors.New("Model policy must select at least one model")
	}
	if !in.TargetAll && len(in.UserIds) == 0 && len(in.DeptIds) == 0 {
		return errors.New("Model policy must select at least one user or department")
	}
	// 关联表是联合主键，重复 id 会撞唯一约束并变成 500。
	if hasDuplicate(in.ModelIds) || hasDuplicate(in.UserIds) || hasDuplicate(in.DeptIds) {
		return errors.New("Model policy contains duplicate identifiers")
	}
	return nil
}

func hasDuplicate(ids []int) bool {
	seen := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			return true
		}
		seen[id] = struct{}{}
	}
	return false
}

// SaveModelPolicy 在单个事务里写策略及其关联，并 bump 同步 topic。
// in.Id == 0 新建，否则更新。
func SaveModelPolicy(in ModelPolicyInput, operatorId int) (int, error) {
	if err := ValidateModelPolicyInput(&in); err != nil {
		return 0, err
	}
	var policyId int
	err := DB.Transaction(func(tx *gorm.DB) error {
		// 只接受精确行：填了规则行或已删模型的 id，策略会静默空转，必须在写入时拦住。
		if !in.AllModels {
			var count int64
			if err := tx.Model(&Model{}).Where("id IN ? AND name_rule = ?", in.ModelIds, NameRuleExact).Count(&count).Error; err != nil {
				return err
			}
			if int(count) != len(in.ModelIds) {
				return errors.New("Model policy references a model that does not exist")
			}
		}
		if in.Id == 0 {
			now := time.Now().Unix()
			enabled := true
			if in.Enabled != nil {
				enabled = *in.Enabled
			}
			policy := ModelPolicy{
				Name:        in.Name,
				Description: in.Description,
				Effect:      in.Effect,
				Enabled:     enabled,
				TargetAll:   in.TargetAll,
				AllModels:   in.AllModels,
				CreatedBy:   operatorId,
				UpdatedBy:   operatorId,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			if err := tx.Create(&policy).Error; err != nil {
				return err
			}
			policyId = policy.Id
		} else {
			var existing ModelPolicy
			if err := lockForUpdate(tx).Where("id = ?", in.Id).First(&existing).Error; err != nil {
				return err
			}
			// 默认策略只经 SaveDefaultModelPolicy 改：它的 target_all / enabled 不参与判定，
			// 从通用路径写进来会变成「停用了但照样生效」这类无声的不一致。
			if existing.IsDefault {
				return errors.New("Default policy must be edited through its own endpoint")
			}
			fields := map[string]any{
				"name":        in.Name,
				"description": in.Description,
				"effect":      in.Effect,
				"target_all":  in.TargetAll,
				"all_models":  in.AllModels,
				"updated_by":  operatorId,
				"updated_at":  time.Now().Unix(),
			}
			// 请求体没带 enabled 时不动这一列，避免「编辑名称」把停用的策略重新启用。
			if in.Enabled != nil {
				fields["enabled"] = *in.Enabled
			}
			if err := tx.Model(&ModelPolicy{}).Where("id = ?", in.Id).Updates(fields).Error; err != nil {
				return err
			}
			policyId = in.Id
			if err := tx.Where("policy_id = ?", in.Id).Delete(&ModelPolicyModel{}).Error; err != nil {
				return err
			}
			if err := tx.Where("policy_id = ?", in.Id).Delete(&ModelPolicyTarget{}).Error; err != nil {
				return err
			}
		}

		if !in.AllModels {
			modelLinks := make([]ModelPolicyModel, 0, len(in.ModelIds))
			for _, modelId := range in.ModelIds {
				modelLinks = append(modelLinks, ModelPolicyModel{PolicyId: policyId, ModelId: modelId})
			}
			if err := tx.Create(&modelLinks).Error; err != nil {
				return err
			}
		}
		targets := make([]ModelPolicyTarget, 0, len(in.UserIds)+len(in.DeptIds))
		for _, userId := range in.UserIds {
			targets = append(targets, ModelPolicyTarget{PolicyId: policyId, SubjectType: PolicySubjectUser, SubjectId: userId})
		}
		for _, deptId := range in.DeptIds {
			targets = append(targets, ModelPolicyTarget{PolicyId: policyId, SubjectType: PolicySubjectDept, SubjectId: deptId})
		}
		if len(targets) > 0 {
			if err := tx.Create(&targets).Error; err != nil {
				return err
			}
		}
		return bumpSyncTopic(tx, SyncTopicModelPolicies)
	})
	if err != nil {
		return 0, err
	}
	return policyId, nil
}

// DeleteModelPolicy 删除策略及其关联，并 bump 同步 topic。
func DeleteModelPolicy(id int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var existing ModelPolicy
		if err := tx.Select("id", "is_default").Where("id = ?", id).First(&existing).Error; err != nil {
			return err
		}
		if existing.IsDefault {
			return errors.New("Default policy cannot be deleted")
		}
		if err := tx.Where("policy_id = ?", id).Delete(&ModelPolicyModel{}).Error; err != nil {
			return err
		}
		if err := tx.Where("policy_id = ?", id).Delete(&ModelPolicyTarget{}).Error; err != nil {
			return err
		}
		if err := tx.Where("id = ?", id).Delete(&ModelPolicy{}).Error; err != nil {
			return err
		}
		return bumpSyncTopic(tx, SyncTopicModelPolicies)
	})
}

// ValidatePolicySubjects 校验适用对象存在：用户需 role < 100（超级管理员及以上不受策略管控，不可作为对象），部门需存在。
func ValidatePolicySubjects(userIds, deptIds []int) error {
	uniqueUsers := slices.Compact(slices.Sorted(slices.Values(userIds)))
	if len(uniqueUsers) > 0 {
		var count int64
		if err := DB.Model(&User{}).Where("id IN ? AND role < ?", uniqueUsers, common.RoleRootUser).Count(&count).Error; err != nil {
			return err
		}
		if int(count) != len(uniqueUsers) {
			return errors.New("Model policy references a user that does not exist")
		}
	}
	uniqueDepts := slices.Compact(slices.Sorted(slices.Values(deptIds)))
	if len(uniqueDepts) > 0 {
		var count int64
		if err := DB.Model(&Department{}).Where("id IN ?", uniqueDepts).Count(&count).Error; err != nil {
			return err
		}
		if int(count) != len(uniqueDepts) {
			return errors.New("Model policy references a department that does not exist")
		}
	}
	return nil
}

// SetModelPolicyEnabled 只切换启用状态，不碰名称 / 效果 / 关联。
// 列表行内开关走这里：详情会剔除已删模型与用户，整份回写会静默丢掉这些关联。
func SetModelPolicyEnabled(id int, enabled bool, operatorId int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var existing ModelPolicy
		if err := lockForUpdate(tx).Where("id = ?", id).First(&existing).Error; err != nil {
			return err
		}
		if existing.IsDefault && !enabled {
			return errors.New("Default policy cannot be disabled")
		}
		// 停用走 map 写：Updates(struct) 会把 false 当零值跳过。
		if err := tx.Model(&ModelPolicy{}).Where("id = ?", id).Updates(map[string]any{
			"enabled":    enabled,
			"updated_by": operatorId,
			"updated_at": time.Now().Unix(),
		}).Error; err != nil {
			return err
		}
		return bumpSyncTopic(tx, SyncTopicModelPolicies)
	})
}

// GetDefaultModelPolicy 返回默认策略那一行（不存在时返回 ErrRecordNotFound）。
func GetDefaultModelPolicy() (*ModelPolicy, error) {
	var policy ModelPolicy
	if err := DB.Where("is_default = ?", true).First(&policy).Error; err != nil {
		return nil, err
	}
	return &policy, nil
}

// SaveDefaultModelPolicy 只改默认策略的效果与模型范围：
//   - mode = "all"：all_models = true，清空关联行
//   - mode = "some"：all_models = false，关联到给定 model_ids（必须都是精确行）
//
// target_all 是「适用对象 = 全部成员」，恒为 true，与模型范围无关。
func SaveDefaultModelPolicy(effect, mode string, modelIds []int, operatorId int) error {
	if effect != PolicyEffectAllow && effect != PolicyEffectDeny {
		return errors.New("Invalid default policy effect")
	}
	if mode != "all" && mode != "some" {
		return errors.New("Default policy mode must be all or some")
	}
	if mode == "some" && len(modelIds) == 0 {
		return errors.New("Default policy must select at least one model")
	}
	if hasDuplicate(modelIds) {
		return errors.New("Default policy contains duplicate identifiers")
	}

	return DB.Transaction(func(tx *gorm.DB) error {
		var policy ModelPolicy
		if err := lockForUpdate(tx).Where("is_default = ?", true).First(&policy).Error; err != nil {
			return err
		}
		if mode == "some" {
			var count int64
			if err := tx.Model(&Model{}).Where("id IN ? AND name_rule = ?", modelIds, NameRuleExact).Count(&count).Error; err != nil {
				return err
			}
			if int(count) != len(modelIds) {
				return errors.New("Default policy references a model that does not exist")
			}
		}
		if err := tx.Model(&ModelPolicy{}).Where("id = ?", policy.Id).Updates(map[string]any{
			"effect": effect,
			// 描述随效果变，切到禁止后仍写「可用范围」会误导。
			"description": defaultPolicyDescription(effect),
			"all_models":  mode == "all",
			"updated_by":  operatorId,
			"updated_at":  time.Now().Unix(),
		}).Error; err != nil {
			return err
		}
		if err := tx.Where("policy_id = ?", policy.Id).Delete(&ModelPolicyModel{}).Error; err != nil {
			return err
		}
		if mode == "some" {
			links := make([]ModelPolicyModel, 0, len(modelIds))
			for _, modelId := range modelIds {
				links = append(links, ModelPolicyModel{PolicyId: policy.Id, ModelId: modelId})
			}
			if err := tx.Create(&links).Error; err != nil {
				return err
			}
		}
		return bumpSyncTopic(tx, SyncTopicModelPolicies)
	})
}

// loadPolicyCatalog 返回「全部模型」的范围：渠道在供的模型 ∪ models 表精确行。
//
// 为什么必须是并集而不是只取 models 表：
//   - 「渠道在供」（abilities.enabled）才代表**能被调用**。只取 models 表会让
//     「渠道能服务但未建档」的模型不在策略视野里 —— 默认「允许 + 全部」时它们
//     会被判成范围外而整体 403，升级即回归（审查 R1）。
//   - 并上 models 精确行，是为了让「已建档但暂未配渠道」的模型也在范围内，
//     否则切到「允许」模式会把它意外判成拒绝。
//
// abilities 的模型名原样收（那是渠道供的真实名字，不做 name_rule 过滤）；
// models 侧仍只取精确行 —— 规则行展开出的具体名不受策略约束，与既有口径一致。
func loadPolicyCatalog() (map[string]struct{}, error) {
	names := make(map[string]struct{})
	var abilityModels []string
	if err := DB.Model(&Ability{}).Where("enabled = ?", true).Distinct("model").Pluck("model", &abilityModels).Error; err != nil {
		return nil, err
	}
	for _, name := range abilityModels {
		names[name] = struct{}{}
	}
	var rows []Model
	if err := DB.Select("model_name").Where("name_rule = ?", NameRuleExact).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		names[row.ModelName] = struct{}{}
	}
	return names, nil
}

// defaultPolicyDescription 默认策略描述随效果变化。
func defaultPolicyDescription(effect string) string {
	if effect == PolicyEffectDeny {
		return "对所有成员默认禁用所选模型的兜底范围"
	}
	return "对所有成员兜底生效的默认可用模型范围"
}
