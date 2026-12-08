package model

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupModelPolicyTestDB(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "policy.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)

	previousDB := DB
	previousType := common.MainDatabaseType()
	DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	initCol()
	require.NoError(t, db.AutoMigrate(&Model{}, &User{}, &Department{}, &ModelPolicy{}, &ModelPolicyModel{}, &ModelPolicyTarget{}, &SystemTask{}, &Ability{}))

	t.Cleanup(func() {
		DB = previousDB
		common.SetMainDatabaseType(previousType)
		initCol()
		modelPolicySnapshotPtr.Store(nil)
		require.NoError(t, sqlDB.Close())
	})
}

// 一条用例 = 一个策略布局 + 一个待判定的 (user, dept, role, model)
type policyCase struct {
	name     string
	policies []policyFixture
	// defaults == nil 表示默认策略为「全部模型」（夹具会自动建这条默认策略）
	defaults *defaultFixture
	user     int
	dept     int
	role     int
	model    string
	want     bool
	why      string
	// uncataloged 为真时故意不把 model 建进 models 表（验证「未建档上游名」）
	uncataloged bool
}

// defaultFixture 覆盖默认策略：mode=all 表示全部精确行，mode=some 只含 models 里的行。
type defaultFixture struct {
	mode   string
	models []string
	// extraModels 只建 catalog 行、不进默认范围
	extraModels []string
	// effect 空串等价 allow：allow = 范围内可用/范围外禁止，deny 相反。
	effect string
}

type policyFixture struct {
	effect    string
	models    []string
	users     []int
	depts     []int
	targetAll bool
	disabled  bool
	ruleRow   bool // models 里的名字建成 name_rule=prefix 的规则行
	// allModels 为真时策略选中「全部模型」（动态包含 models 表全部精确行），忽略 models 字段
	allModels bool
}

func TestAllowsModelTable(t *testing.T) {
	member := common.RoleCommonUser
	cases := []policyCase{
		{
			name: "默认全部模型时不建策略即可用", model: "gpt-4o", user: 1, role: member, want: true,
			why: "默认策略 = 全部模型，等价于旧基线",
		},
		{
			name: "系统管理员豁免", role: common.RoleSystemUser, user: 1, model: "not-in-catalog", want: true,
			why: "role 1000 不受任何策略限制，也不受默认范围限制",
		},
		{
			name: "超级管理员豁免", role: common.RoleRootUser, user: 1, model: "gpt-4o", want: true,
			policies: []policyFixture{{effect: PolicyEffectDeny, models: []string{"gpt-4o"}, targetAll: true}},
			why:      "role 100 与 1000 一样不受策略管控",
		},
		{
			name: "普通管理员（10）不豁免", role: common.RoleAdminUser, user: 1, model: "gpt-4o", want: false,
			policies: []policyFixture{{effect: PolicyEffectDeny, models: []string{"gpt-4o"}, targetAll: true}},
			why:      "只有 role >= 100（超级管理员及以上）豁免",
		},
		{
			name: "禁止策略命中目标", user: 1, role: member, model: "gpt-4o", want: false,
			policies: []policyFixture{{effect: PolicyEffectDeny, models: []string{"gpt-4o"}, targetAll: true}},
		},
		{
			name: "禁止策略不影响其他模型", user: 1, role: member, model: "claude-3-5-sonnet", want: true,
			policies: []policyFixture{{effect: PolicyEffectDeny, models: []string{"gpt-4o"}, targetAll: true}},
		},
		{
			name: "默认指定模型时不在此列不可用", user: 1, role: member, model: "gpt-4o", want: false,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}, extraModels: []string{"gpt-4o"}},
			why:      "gpt-4o 在 catalog 里，但不在默认范围里",
		},
		{
			name: "默认指定模型里的模型可用", user: 1, role: member, model: "base-model", want: true,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}},
		},
		{
			name: "允许策略给默认之外的模型加法", user: 5, role: member, model: "extra-model", want: true,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}},
			policies: []policyFixture{{effect: PolicyEffectAllow, models: []string{"extra-model"}, users: []int{5}}},
			why:      "可用范围 = 默认 + 允许（并集）",
		},
		{
			name: "允许策略不影响未命中的用户", user: 6, role: member, model: "base-model", want: true,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}},
			policies: []policyFixture{{effect: PolicyEffectAllow, models: []string{"other-model"}, users: []int{5}}},
			why:      "旧实现的 covered 会让用户 6 连默认范围内的模型都失去",
		},
		{
			name: "允许策略按部门命中加法", user: 6, dept: 3, role: member, model: "extra-model", want: true,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}},
			policies: []policyFixture{{effect: PolicyEffectAllow, models: []string{"extra-model"}, depts: []int{3}}},
		},
		{
			name: "禁止策略从并集里减法", user: 5, role: member, model: "base-model", want: false,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}},
			policies: []policyFixture{{effect: PolicyEffectDeny, models: []string{"base-model"}, users: []int{5}}},
		},
		{
			name: "允许与禁止同时命中以禁止为准", user: 5, role: member, model: "base-model", want: false,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}},
			policies: []policyFixture{
				{effect: PolicyEffectAllow, models: []string{"base-model"}, users: []int{5}},
				{effect: PolicyEffectDeny, models: []string{"base-model"}, users: []int{5}},
			},
		},
		{
			name: "允许多条取并集", user: 5, role: member, model: "extra-model", want: true,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}},
			policies: []policyFixture{
				{effect: PolicyEffectAllow, models: []string{"extra-model"}, users: []int{7}},
				{effect: PolicyEffectAllow, models: []string{"extra-model"}, users: []int{5}},
			},
		},
		{
			name: "停用策略不参与判定", user: 1, role: member, model: "gpt-4o", want: true,
			policies: []policyFixture{{effect: PolicyEffectDeny, models: []string{"gpt-4o"}, targetAll: true, disabled: true}},
		},
		{
			name: "规则行不参与策略匹配", user: 1, role: member, model: "deepseek-r1", want: true,
			policies: []policyFixture{{effect: PolicyEffectDeny, models: []string{"deepseek"}, targetAll: true, ruleRow: true}},
			why:      "策略只认精确行（name_rule = 0）",
		},
		{
			name: "默认允许+指定范围：范围内可用", user: 1, role: member, model: "base-model", want: true,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}, effect: PolicyEffectAllow},
		},
		{
			name: "默认允许+指定范围：范围外禁止", user: 1, role: member, model: "outside", want: false,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}, effect: PolicyEffectAllow, extraModels: []string{"outside"}},
			why:      "默认策略完整定义基线：允许时范围外一律禁止",
		},
		{
			name: "默认禁止+指定范围：范围内禁止", user: 1, role: member, model: "base-model", want: false,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}, effect: PolicyEffectDeny},
		},
		{
			name: "默认禁止+指定范围：范围外可用", user: 1, role: member, model: "outside", want: true,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}, effect: PolicyEffectDeny, extraModels: []string{"outside"}},
			why:      "禁止语义相反：只拦范围内的",
		},
		{
			name: "默认允许+全部模型：全部可用", user: 1, role: member, model: "gpt-4o", want: true,
			defaults: &defaultFixture{mode: "all", effect: PolicyEffectAllow},
		},
		{
			name: "默认禁止+全部模型：全部禁止", user: 1, role: member, model: "gpt-4o", want: false,
			defaults: &defaultFixture{mode: "all", effect: PolicyEffectDeny},
			why:      "全禁止是合法配置",
		},
		{
			name: "允许策略能从默认范围外加法", user: 5, role: member, model: "outside", want: true,
			defaults: &defaultFixture{mode: "some", models: []string{"base-model"}, effect: PolicyEffectAllow, extraModels: []string{"outside"}},
			policies: []policyFixture{{effect: PolicyEffectAllow, models: []string{"outside"}, users: []int{5}}},
			why:      "自定义允许策略叠加在默认基线之上",
		},
		{
			name: "未建档上游名默认不可用", user: 1, role: member, model: "not-in-catalog", want: false,
			uncataloged: true,
			why:         "默认「全部」只认 models 表里的精确行",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupModelPolicyTestDB(t)
			// 被测模型名直接建进 catalog；不顺带建策略引用的模型行，
			// 否则「默认不在此列」这类用例会假通过。
			if tc.model != "" && !tc.uncataloged {
				require.NoError(t, mustModelRowErr(tc.model, false))
			}
			seedDefault(t, tc.defaults)
			for _, p := range tc.policies {
				require.NoError(t, seedPolicy(t, p))
			}
			require.NoError(t, InitModelPolicyCache())

			got := AllowsModelCached(tc.user, tc.dept, tc.role, tc.model)
			assert.Equal(t, tc.want, got, tc.why)
		})
	}
}

// 默认策略收窄后，之前默认范围内的模型必须被收回。
func TestDefaultScopeNarrowsAfterRebuild(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, mustModelRowErr("gpt-4o", false))
	seedDefault(t, nil) // 全部模型
	require.NoError(t, InitModelPolicyCache())

	ok := AllowsModelCached(1, 0, common.RoleCommonUser, "gpt-4o")
	require.True(t, ok)

	// 收窄成只含另一个模型：部分唯一索引只允许一条默认策略，先删旧的。
	require.NoError(t, DB.Where("is_default = ?", true).Delete(&ModelPolicy{}).Error)
	seedDefault(t, &defaultFixture{mode: "some", models: []string{"only-this"}})
	require.NoError(t, InitModelPolicyCache())

	ok = AllowsModelCached(1, 0, common.RoleCommonUser, "gpt-4o")
	assert.False(t, ok, "默认范围收窄后旧模型必须被收回")
}

// 默认范围只含精确行：下架行仍算在内，规则行展开出的名字不算。
func TestDefaultScopeBoundaries(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, DB.Create(&Model{ModelName: "off-shelf", Status: 0}).Error)
	require.NoError(t, DB.Create(&Model{ModelName: "rule-", NameRule: NameRulePrefix, Status: 1}).Error)
	seedDefault(t, nil) // 全部模型
	require.NoError(t, InitModelPolicyCache())

	ok := AllowsModelCached(1, 0, common.RoleCommonUser, "off-shelf")
	assert.True(t, ok, "下架不并入策略判定，由 IsModelRetiredCached 单独拦")

	ok = AllowsModelCached(1, 0, common.RoleCommonUser, "rule-child")
	assert.False(t, ok, "默认「全部」只认精确行")

	// 登记在 fork/README.md 的取舍：规则行覆盖的名字平台认为已上架，策略却判为无权。
	// 产品里没有配置 name_rule 的入口，需要供给这类模型时补精确行。
	listed, err := IsModelListed("rule-child")
	require.NoError(t, err)
	assert.True(t, listed, "规则行仍然算「已上架」（IsModelListed）——所以拒用的是策略，不是上架状态")
}

// 缺默认策略时 fail-closed：不退化成全开放。
func TestMissingDefaultPolicyFailsClosed(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, InitModelPolicyCache())

	ok := AllowsModelCached(1, 0, common.RoleCommonUser, "gpt-4o")
	assert.False(t, ok, "缺默认策略时 fail-closed")
}

func TestFilterModelsKeepsOnlyAllowed(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, mustModelRowErr("gpt-4o", false))
	require.NoError(t, mustModelRowErr("claude-3-5-sonnet", false))
	seedDefault(t, nil)
	require.NoError(t, seedPolicy(t, policyFixture{effect: PolicyEffectDeny, models: []string{"gpt-4o"}, targetAll: true}))
	require.NoError(t, InitModelPolicyCache())

	got := FilterModelsCached(1, 0, common.RoleCommonUser, []string{"gpt-4o", "claude-3-5-sonnet"})
	assert.Equal(t, []string{"claude-3-5-sonnet"}, got)
}

// 列表出口的豁免阈值必须与 allows 同口径：role 100/1000 原样返回，role 10 仍被过滤。
func TestFilterModelsRoleThresholdMatchesAllows(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, mustModelRowErr("gpt-4o", false))
	require.NoError(t, mustModelRowErr("claude-3-5-sonnet", false))
	seedDefault(t, nil)
	require.NoError(t, seedPolicy(t, policyFixture{effect: PolicyEffectDeny, models: []string{"gpt-4o"}, targetAll: true}))
	require.NoError(t, InitModelPolicyCache())

	names := []string{"gpt-4o", "claude-3-5-sonnet"}
	cases := []struct {
		name string
		role int
		want []string
		why  string
	}{
		{name: "超级管理员豁免", role: common.RoleRootUser, want: names, why: "role 100 在列表出口同样不受策略限制"},
		{name: "系统管理员豁免", role: common.RoleSystemUser, want: names, why: "role 1000 在列表出口不受策略限制"},
		{name: "普通管理员不豁免", role: common.RoleAdminUser, want: []string{"claude-3-5-sonnet"}, why: "role 10 仍受策略管控"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, FilterModelsCached(1, 0, c.role, names), c.why)
		})
	}
}

func TestFilterModelsAnonymousSeesPublicPool(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, mustModelRowErr("gpt-4o", false))
	require.NoError(t, mustModelRowErr("claude-3-5-sonnet", false))
	seedDefault(t, nil)
	require.NoError(t, seedPolicy(t, policyFixture{effect: PolicyEffectAllow, models: []string{"gpt-4o"}, users: []int{7}}))
	require.NoError(t, InitModelPolicyCache())

	got := FilterModelsCached(0, 0, 0, []string{"gpt-4o", "claude-3-5-sonnet"})
	// 默认「全部」包含两者；允许策略是纯加法，不影响未授权用户。
	assert.Equal(t, []string{"gpt-4o", "claude-3-5-sonnet"}, got, "默认范围内的模型对未登录用户也可见")
}

func TestSoftDeletedModelRowIsDropped(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, mustModelRowErr("gpt-4o", false))
	seedDefault(t, nil)
	require.NoError(t, seedPolicy(t, policyFixture{effect: PolicyEffectDeny, models: []string{"gpt-4o"}, targetAll: true}))
	// 软删策略引用的模型行：策略的模型集合随之变空 → 整条策略无效
	require.NoError(t, DB.Where("model_name = ?", "gpt-4o").Delete(&Model{}).Error)
	require.NoError(t, InitModelPolicyCache())

	// 模型行被软删后：策略里的关联失效，且默认「全部」也不含它
	allowed := AllowsModelCached(1, 0, common.RoleCommonUser, "gpt-4o")
	assert.False(t, allowed, "软删模型不在任何范围内")
}

func TestDeletedUserTargetIsDropped(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, mustModelRowErr("gpt-4o", false))
	seedDefault(t, nil)
	require.NoError(t, DB.Create(&User{Id: 7, Username: "u7", Role: common.RoleCommonUser, AffCode: "aff7"}).Error)
	require.NoError(t, seedPolicy(t, policyFixture{effect: PolicyEffectAllow, models: []string{"gpt-4o"}, users: []int{7}}))
	// 软删该用户：白名单目标失效 → 整条无效 → 不私有化
	require.NoError(t, DB.Delete(&User{Id: 7}).Error)
	require.NoError(t, InitModelPolicyCache())

	allowed := AllowsModelCached(1, 0, common.RoleCommonUser, "gpt-4o")
	assert.True(t, allowed, "已删用户不再作为策略目标，导致白名单整条失效")
}

// ---- 夹具 ----

// 同名模型行复用已有 id：uk_model_name_delete_at 在多条同名行上会冲突。
func mustModelRow(t *testing.T, name string, ruleRow bool) int {
	t.Helper()
	var existing Model
	if err := DB.Where("model_name = ? AND deleted_at IS NULL", name).First(&existing).Error; err == nil {
		return existing.Id
	}
	rule := NameRuleExact
	if ruleRow {
		rule = NameRulePrefix
	}
	row := Model{ModelName: name, NameRule: rule, Status: 1}
	require.NoError(t, DB.Create(&row).Error)
	return row.Id
}

// mustUserRow 保证用户目标真实存在：编译期会剪掉不存在的用户。
func mustUserRow(t *testing.T, id int) {
	t.Helper()
	var existing User
	if err := DB.Where("id = ?", id).First(&existing).Error; err == nil {
		return
	}
	// users.aff_code 是唯一索引，多行空串会撞约束。
	require.NoError(t, DB.Create(&User{
		Id:       id,
		Username: fmt.Sprintf("u%d", id),
		Role:     common.RoleCommonUser,
		AffCode:  fmt.Sprintf("aff%d", id),
	}).Error)
}

func mustDeptRow(t *testing.T, id int) {
	t.Helper()
	var existing Department
	if err := DB.Where("id = ?", id).First(&existing).Error; err == nil {
		return
	}
	require.NoError(t, DB.Create(&Department{Id: id, Name: fmt.Sprintf("d%d", id)}).Error)
}

func seedPolicy(t *testing.T, f policyFixture) error {
	t.Helper()
	var count int64
	require.NoError(t, DB.Model(&ModelPolicy{}).Count(&count).Error)
	p := ModelPolicy{
		Name:      fmt.Sprintf("p-%s-%d", f.effect, count+1),
		Effect:    f.effect,
		Enabled:   true,
		TargetAll: f.targetAll,
		AllModels: f.allModels,
	}
	if err := DB.Create(&p).Error; err != nil {
		return err
	}
	// Enabled 带 `default:true`，GORM 建行会跳过 false 零值，停用必须建完再改。
	if f.disabled {
		if err := DB.Model(&ModelPolicy{}).Where("id = ?", p.Id).Update("enabled", false).Error; err != nil {
			return err
		}
	}
	for _, name := range f.models {
		id := mustModelRow(t, name, f.ruleRow)
		if err := DB.Create(&ModelPolicyModel{PolicyId: p.Id, ModelId: id}).Error; err != nil {
			return err
		}
	}
	for _, uid := range f.users {
		mustUserRow(t, uid)
		if err := DB.Create(&ModelPolicyTarget{PolicyId: p.Id, SubjectType: PolicySubjectUser, SubjectId: uid}).Error; err != nil {
			return err
		}
	}
	for _, did := range f.depts {
		// 999 是「不存在的部门」用例，故意不建行。
		if did != 999 {
			mustDeptRow(t, did)
		}
		if err := DB.Create(&ModelPolicyTarget{PolicyId: p.Id, SubjectType: PolicySubjectDept, SubjectId: did}).Error; err != nil {
			return err
		}
	}
	return nil
}

func TestValidateModelPolicyInputRejectsDuplicateIds(t *testing.T) {
	// 关联表是联合主键，重复 id 会在写库时撞唯一约束变成 500，必须在入口拒绝。
	id := 7
	for _, in := range []*ModelPolicyInput{
		{Name: "n", Effect: PolicyEffectDeny, TargetAll: true, ModelIds: []int{id, id}},
		{Name: "n", Effect: PolicyEffectDeny, TargetAll: false, ModelIds: []int{id}, UserIds: []int{7, 7}},
		{Name: "n", Effect: PolicyEffectDeny, TargetAll: false, ModelIds: []int{id}, DeptIds: []int{3, 3}},
	} {
		assert.Error(t, ValidateModelPolicyInput(in), "重复标识必须被拒绝")
	}
}

func TestValidatePolicySubjectsAcceptsExisting(t *testing.T) {
	setupModelPolicyTestDB(t)
	mustUserRow(t, 7)
	mustDeptRow(t, 3)
	require.NoError(t, ValidatePolicySubjects([]int{7}, []int{3}))
}

func TestValidatePolicySubjectsRejectsSystemAdmin(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, DB.Create(&User{Id: 9, Username: "sys", Role: common.RoleSystemUser, AffCode: "aff9"}).Error)
	assert.Error(t, ValidatePolicySubjects([]int{9}, nil), "系统管理员不进策略")
}

func TestValidatePolicySubjectsRejectsSuperAdmin(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, DB.Create(&User{Id: 10, Username: "root", Role: common.RoleRootUser, AffCode: "aff10"}).Error)
	assert.Error(t, ValidatePolicySubjects([]int{10}, nil), "超级管理员不进策略（不受管控）")
}

// 模型范围只认精确行：填了规则行或已删模型的 id，策略会静默空转，写入时必须拒绝。
func TestSaveModelPolicyRejectsInexactModel(t *testing.T) {
	setupModelPolicyTestDB(t)
	mustUserRow(t, 7)
	require.NoError(t, mustModelRowErr("gpt", true)) // name_rule = prefix 的规则行
	var ruleRow Model
	require.NoError(t, DB.Where("model_name = ?", "gpt").First(&ruleRow).Error)

	_, err := SaveModelPolicy(ModelPolicyInput{
		Name: "rule-scoped", Effect: PolicyEffectAllow, Enabled: common.GetPointer(true),
		ModelIds: []int{ruleRow.Id}, UserIds: []int{7},
	}, 1)
	assert.ErrorContains(t, err, "references a model that does not exist", "规则行不能被策略引用")

	_, err = SaveModelPolicy(ModelPolicyInput{
		Name: "ghost-scoped", Effect: PolicyEffectAllow, Enabled: common.GetPointer(true),
		ModelIds: []int{987654}, UserIds: []int{7},
	}, 1)
	assert.ErrorContains(t, err, "references a model that does not exist", "不存在的模型 id 必须被拒绕")
}

// 「全部模型」的范围在编译期定死，两个会改动它的 topic 回调都必须重建策略快照：
// 模型目录（新增 / 改名 / 软删）与渠道（abilities 的供给面）。
func TestCatalogSyncTopicsRebuildPolicySnapshot(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "main.go"))
	require.NoError(t, err)
	src := string(source)
	for _, topic := range []string{"SyncTopicModels", "SyncTopicChannels"} {
		start := strings.Index(src, "RegisterSyncTopic(model."+topic)
		require.GreaterOrEqual(t, start, 0, "%s topic 必须注册回调", topic)
		block := src[start:]
		if next := strings.Index(block[1:], "RegisterSyncTopic("); next >= 0 {
			block = block[:next+1]
		}
		assert.Contains(t, block, "InitModelPolicyCache()",
			"%s 变更后必须重建策略快照，否则范围停在旧值", topic)
	}
}

// seedDefault 写一条默认策略。f == nil 表示「全部模型」。
func seedDefault(t *testing.T, f *defaultFixture) {
	t.Helper()
	// 默认策略的 target_all 恒 true，模型范围由 all_models 表达。
	allModels := f == nil || f.mode == "all"
	effect := PolicyEffectAllow
	if f != nil && f.effect != "" {
		effect = f.effect
	}
	policy := ModelPolicy{
		Name:      "默认策略",
		Effect:    effect,
		Enabled:   true,
		TargetAll: true,
		AllModels: allModels,
		IsDefault: true,
	}
	require.NoError(t, DB.Create(&policy).Error)
	if f == nil {
		return
	}
	for _, name := range f.extraModels {
		require.NoError(t, mustModelRowErr(name, false))
	}
	if f.mode == "all" {
		return
	}
	for _, name := range f.models {
		id := mustModelRow(t, name, false)
		require.NoError(t, DB.Create(&ModelPolicyModel{PolicyId: policy.Id, ModelId: id}).Error)
	}
}

// mustModelRowErr 建一条精确模型行（供「默认全部」用例预置数据）。
func mustModelRowErr(name string, ruleRow bool) error {
	var existing Model
	if err := DB.Where("model_name = ? AND deleted_at IS NULL", name).First(&existing).Error; err == nil {
		return nil
	}
	rule := NameRuleExact
	if ruleRow {
		rule = NameRulePrefix
	}
	return DB.Create(&Model{ModelName: name, NameRule: rule, Status: 1}).Error
}

// 自定义策略也可以选「全部模型」：动态包含 models 表里全部精确行（含之后新增的）。
func TestCustomPolicyAllModels(t *testing.T) {
	member := common.RoleCommonUser
	cases := []struct {
		name   string
		policy policyFixture
		model  string
		user   int
		want   bool
	}{
		{
			name:   "允许策略选全部模型时覆盖默认范围外的模型",
			policy: policyFixture{effect: PolicyEffectAllow, users: []int{5}, allModels: true},
			model:  "outside-default", user: 5, want: true,
		},
		{
			name:   "禁止策略选全部模型时禁用一切",
			policy: policyFixture{effect: PolicyEffectDeny, targetAll: true, allModels: true},
			model:  "outside-default", user: 5, want: false,
		},
		{
			name:   "未命中策略的用户仍按默认范围",
			policy: policyFixture{effect: PolicyEffectAllow, users: []int{5}, allModels: true},
			model:  "outside-default", user: 6, want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupModelPolicyTestDB(t)
			require.NoError(t, mustModelRowErr("outside-default", false))
			require.NoError(t, DB.Create(&Model{ModelName: "base-model", Status: 1}).Error)
			seedDefault(t, &defaultFixture{mode: "some", models: []string{"base-model"}})
			require.NoError(t, seedPolicy(t, tc.policy))
			require.NoError(t, InitModelPolicyCache())

			got := AllowsModelCached(tc.user, 0, member, tc.model)
			assert.Equal(t, tc.want, got)
		})
	}
}

// 「全部模型」是动态的：策略建好之后新加的模型也被覆盖。
func TestCustomPolicyAllModelsIsDynamic(t *testing.T) {
	setupModelPolicyTestDB(t)
	seedDefault(t, &defaultFixture{mode: "some", models: []string{"base-model"}})
	require.NoError(t, mustModelRowErr("base-model", false))
	require.NoError(t, seedPolicy(t, policyFixture{effect: PolicyEffectAllow, users: []int{5}, allModels: true}))
	require.NoError(t, InitModelPolicyCache())

	// 策略之后才加的模型
	require.NoError(t, DB.Create(&Model{ModelName: "added-later", Status: 1}).Error)
	require.NoError(t, InitModelPolicyCache())

	got := AllowsModelCached(5, 0, common.RoleCommonUser, "added-later")
	assert.True(t, got, "全部模型是动态的，后加的模型也应被覆盖")
}

// 系统管理员不受任何策略限制，包括「默认全禁止」。
func TestSystemAdminBypassesDefaultDeny(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, mustModelRowErr("gpt-4o", false))
	seedDefault(t, &defaultFixture{mode: "all", effect: PolicyEffectDeny})
	require.NoError(t, InitModelPolicyCache())

	ok := AllowsModelCached(1, 0, common.RoleSystemUser, "gpt-4o")
	assert.True(t, ok, "role 1000 不受任何策略（含默认禁止）限制")
}

// 超级管理员同样不受任何策略限制，包括「默认全禁止」。
func TestSuperAdminBypassesDefaultDeny(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, mustModelRowErr("gpt-4o", false))
	seedDefault(t, &defaultFixture{mode: "all", effect: PolicyEffectDeny})
	require.NoError(t, InitModelPolicyCache())

	ok := AllowsModelCached(1, 0, common.RoleRootUser, "gpt-4o")
	assert.True(t, ok, "role 100 不受任何策略（含默认禁止）限制")
}

// 默认范围收窄到不含某模型且效果为允许时，该模型必须被收回。
func TestDefaultAllowNarrowingRevokesModel(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, mustModelRowErr("gpt-4o", false))
	require.NoError(t, mustModelRowErr("only-this", false))
	seedDefault(t, &defaultFixture{mode: "all", effect: PolicyEffectAllow})
	require.NoError(t, InitModelPolicyCache())

	ok := AllowsModelCached(1, 0, common.RoleCommonUser, "gpt-4o")
	require.True(t, ok)

	require.NoError(t, DB.Where("is_default = ?", true).Delete(&ModelPolicy{}).Error)
	seedDefault(t, &defaultFixture{mode: "some", models: []string{"only-this"}, effect: PolicyEffectAllow})
	require.NoError(t, InitModelPolicyCache())

	ok = AllowsModelCached(1, 0, common.RoleCommonUser, "gpt-4o")
	assert.False(t, ok, "默认允许收窄后，范围外的模型必须被收回")
}

// 默认「全部模型」的动态语义——策略建好之后新增的模型自动可用。
// 生产上靠 main.go 的 SyncTopicModels 回调重建快照，这里手动模拟那一步。
func TestDefaultAllCoversLaterAddedModel(t *testing.T) {
	setupModelPolicyTestDB(t)
	seedDefault(t, &defaultFixture{mode: "all", effect: PolicyEffectAllow})
	require.NoError(t, InitModelPolicyCache())

	// 管理员后来在「平台模型」里新增了一个
	require.NoError(t, DB.Create(&Model{ModelName: "added-later", Status: 1, NameRule: NameRuleExact}).Error)
	require.NoError(t, InitModelPolicyCache())

	ok := AllowsModelCached(1, 0, common.RoleCommonUser, "added-later")
	assert.True(t, ok, "默认全部模型时，新增模型应自动可用")
}

// 默认「指定模型」时，新增模型不在范围里 → 不可用。
func TestDefaultSomeExcludesLaterAddedModel(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, mustModelRowErr("picked", false))
	seedDefault(t, &defaultFixture{mode: "some", models: []string{"picked"}, effect: PolicyEffectAllow})
	require.NoError(t, InitModelPolicyCache())

	require.NoError(t, DB.Create(&Model{ModelName: "added-later", Status: 1, NameRule: NameRuleExact}).Error)
	require.NoError(t, InitModelPolicyCache())

	ok := AllowsModelCached(1, 0, common.RoleCommonUser, "added-later")
	assert.False(t, ok, "默认指定模型时，新增模型默认不可用")

	ok = AllowsModelCached(1, 0, common.RoleCommonUser, "picked")
	assert.True(t, ok, "已选的模型仍可用")
}

// 判定优先级全表。默认效果 × 自定义策略 × 是否命中 × 是否在默认范围。
func TestPolicyPrecedenceMatrix(t *testing.T) {
	member := common.RoleCommonUser
	type row struct {
		name      string
		defEffect string
		defModels []string // nil = 全部模型
		policies  []policyFixture
		user      int
		model     string
		want      bool
	}
	cases := []row{
		{"默认允许/全部，无策略", PolicyEffectAllow, nil, nil, 1, "m", true},
		{"默认允许/指定，模型在范围内", PolicyEffectAllow, []string{"m"}, nil, 1, "m", true},
		{"默认允许/指定，模型在范围外", PolicyEffectAllow, []string{"other"}, nil, 1, "m", false},
		{
			"默认允许/指定，允许策略把范围外模型加给该用户", PolicyEffectAllow, []string{"other"},
			[]policyFixture{{effect: PolicyEffectAllow, models: []string{"m"}, users: []int{1}}}, 1, "m", true,
		},
		{
			"默认允许/指定，允许策略加给别的用户", PolicyEffectAllow, []string{"other"},
			[]policyFixture{{effect: PolicyEffectAllow, models: []string{"m"}, users: []int{99}}}, 1, "m", false,
		},
		{
			"默认允许/全部，禁止策略命中", PolicyEffectAllow, nil,
			[]policyFixture{{effect: PolicyEffectDeny, models: []string{"m"}, targetAll: true}}, 1, "m", false,
		},
		{"默认禁止/全部，无策略", PolicyEffectDeny, nil, nil, 1, "m", false},
		{"默认禁止/指定，模型在范围外", PolicyEffectDeny, []string{"other"}, nil, 1, "m", true},
		{
			"默认禁止/全部，允许策略加给该用户", PolicyEffectDeny, nil,
			[]policyFixture{{effect: PolicyEffectAllow, models: []string{"m"}, users: []int{1}}}, 1, "m", true,
		},
		{
			"默认禁止/全部，禁止策略命中别人的不误伤", PolicyEffectDeny, []string{"other"},
			[]policyFixture{{effect: PolicyEffectDeny, models: []string{"x"}, targetAll: true}}, 1, "m", true,
		},
		{
			"同用户同模型允许+禁止 → 禁止优先", PolicyEffectAllow, []string{"other"},
			[]policyFixture{
				{effect: PolicyEffectAllow, models: []string{"m"}, users: []int{1}},
				{effect: PolicyEffectDeny, models: []string{"m"}, users: []int{1}},
			}, 1, "m", false,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setupModelPolicyTestDB(t)
			// 被测模型与默认范围里的模型都要有 catalog 行
			require.NoError(t, mustModelRowErr("m", false))
			for _, n := range c.defModels {
				require.NoError(t, mustModelRowErr(n, false))
			}
			for _, p := range c.policies {
				for _, n := range p.models {
					require.NoError(t, mustModelRowErr(n, false))
				}
			}
			seedDefault(t, &defaultFixture{mode: modeOf(c.defModels), models: c.defModels, effect: c.defEffect})
			for _, p := range c.policies {
				require.NoError(t, seedPolicy(t, p))
			}
			require.NoError(t, InitModelPolicyCache())

			got := AllowsModelCached(c.user, 0, member, c.model)
			assert.Equal(t, c.want, got)
		})
	}
}

func modeOf(models []string) string {
	if models == nil {
		return "all"
	}
	return "some"
}

// 回归（审查 R1）：默认「全部模型」的范围必须覆盖「渠道在供但未建档」的模型。
//
// 升级前这类模型能正常调用（策略不存在）；升级后若范围只认 models 表，
// 它们会对所有 role < 1000 的成员返回 403 —— 大面积回归。
func TestDefaultAllCoversAbilityOnlyModel(t *testing.T) {
	setupModelPolicyTestDB(t)
	// 只建 ability（渠道在供），不建 models 行（未建档）
	require.NoError(t, DB.Create(&Ability{
		Group: "default", Model: "upstream-only", ChannelId: 1, Enabled: true,
	}).Error)
	seedDefault(t, &defaultFixture{mode: "all", effect: PolicyEffectAllow})
	require.NoError(t, InitModelPolicyCache())

	assert.True(t, AllowsModelCached(1, 0, common.RoleCommonUser, "upstream-only"),
		"默认允许+全部时，渠道在供但未建档的模型应放行")

	assert.Equal(t, []string{"upstream-only"},
		FilterModelsCached(1, 0, common.RoleCommonUser, []string{"upstream-only"}),
		"列表出口也应保留它")
}

// 未启用的 ability 不算在供，不应被默认范围覆盖。
func TestDefaultAllIgnoresDisabledAbility(t *testing.T) {
	setupModelPolicyTestDB(t)
	require.NoError(t, DB.Create(&Ability{
		Group: "default", Model: "retired-upstream", ChannelId: 1, Enabled: false,
	}).Error)
	seedDefault(t, &defaultFixture{mode: "all", effect: PolicyEffectAllow})
	require.NoError(t, InitModelPolicyCache())

	assert.False(t, AllowsModelCached(1, 0, common.RoleCommonUser, "retired-upstream"),
		"渠道已停用的模型不该被默认范围覆盖")
}
