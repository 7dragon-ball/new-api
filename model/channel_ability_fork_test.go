package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// [FORK] 新增供应关系：channels.models 是权威，abilities 是重建产物。
func TestAddAbilityWritesChannelModelsAndAbilities(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{
		Name:     "ability-add",
		Key:      "test-key",
		Models:   "existing-model",
		Group:    "default",
		Status:   common.ChannelStatusEnabled,
		Weight:   common.GetPointer(uint(3)),
		Priority: common.GetPointer(int64(7)),
	}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	_, err := AddAbility("new-model", channel.Id, "", "", 5)
	require.NoError(t, err)

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Contains(t, stored.GetModels(), "existing-model")
	assert.Contains(t, stored.GetModels(), "new-model", "the model name must land in channels.models")

	var row Ability
	require.NoError(t, DB.Where(commonGroupCol+" = ? AND model = ? AND channel_id = ?", "default", "new-model", channel.Id).First(&row).Error)
	require.NotNil(t, row.Priority)
	assert.Equal(t, int64(5), *row.Priority, "the requested priority wins over channels.priority")
	assert.Equal(t, uint(3), row.Weight, "weight follows the channel")
	assert.True(t, row.Enabled)

	// The pre-existing relation keeps the channel priority (UpdateAbilities 的保留语义).
	// GORM 的 First 会把 dest 里已填的主键一起带进 WHERE，这里必须换一个新变量。
	var kept Ability
	require.NoError(t, DB.Where(commonGroupCol+" = ? AND model = ? AND channel_id = ?", "default", "existing-model", channel.Id).First(&kept).Error)
	require.NotNil(t, kept.Priority)
	assert.Equal(t, int64(7), *kept.Priority)
}

// [FORK] 关系已存在时幂等成功：不报错、不覆盖库里的 priority，并清掉停供标记。
// 前端靠这条 200 走完「新增成功」的清理路径，不再留下永不消失的新增行。
func TestAddAbilityIsIdempotentWhenRelationExists(t *testing.T) {
	useScheduledChannelDatabase(t)
	priority := int64(3)
	channel := &Channel{Name: "ability-dup", Key: "k", Models: "dup-model", Group: "default", Status: common.ChannelStatusEnabled, Priority: &priority}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	// 先把这条关系标成停供
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, channel, "dup-model")
	}))

	// 调用方传界面 1（库值 999），但库里已是 3 —— 必须保留 3
	binding, err := AddAbility("dup-model", channel.Id, "default", "", 999)
	require.NoError(t, err)
	assert.Equal(t, int64(3), binding.Priority, "the binding reports the stored priority, not the request")
	assert.Equal(t, "dup-model", binding.UpstreamModel)

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.NotContains(t, suppressedSetOf(stored), "dup-model", "re-binding clears the suppression")
	assert.Equal(t, "dup-model", stored.Models, "models unchanged")

	var row Ability
	require.NoError(t, DB.Where(commonGroupCol+" = ? AND model = ? AND channel_id = ?", "default", "dup-model", channel.Id).First(&row).Error)
	require.NotNil(t, row.Priority)
	assert.Equal(t, int64(3), *row.Priority, "the stored priority wins over the request")
}

func TestAddAbilityWritesModelMapping(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "ability-map", Key: "k", Models: "upstream-a", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)

	binding, err := AddAbility("platform-model", channel.Id, "default", "upstream-a", 1)
	require.NoError(t, err)
	assert.Equal(t, "upstream-a", binding.UpstreamModel, "the binding reports the alias target")

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Contains(t, stored.GetModels(), "platform-model")
	var mapping map[string]string
	require.NoError(t, common.UnmarshalJsonStr(stored.GetModelMapping(), &mapping))
	assert.Equal(t, "upstream-a", mapping["platform-model"])
}

// [FORK] 回归：model_mapping 存成 JSON null 时，新增关系不能 panic（"null" 解析成 nil map）。
func TestAddAbilityWithNullModelMapping(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{
		Name: "ability-null-map", Key: "k", Models: "m1", Group: "default",
		Status: common.ChannelStatusEnabled, ModelMapping: common.GetPointer("null"),
	}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	_, err := AddAbility("m2", channel.Id, "default", "upstream-m2", 1)
	require.NoError(t, err)

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Contains(t, stored.GetModels(), "m2")
	var mapping map[string]string
	require.NoError(t, common.UnmarshalJsonStr(stored.GetModelMapping(), &mapping))
	assert.Equal(t, "upstream-m2", mapping["m2"])
}

func TestAddAbilityKeepsExistingMappingWhenNoUpstreamGiven(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{
		Name: "ability-keep-map", Key: "k", Models: "other", Group: "default",
		Status: common.ChannelStatusEnabled, ModelMapping: common.GetPointer(`{"other":"real-other"}`),
	}
	require.NoError(t, DB.Create(channel).Error)

	_, err := AddAbility("plain-model", channel.Id, "default", "", 2)
	require.NoError(t, err)

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	var mapping map[string]string
	require.NoError(t, common.UnmarshalJsonStr(stored.GetModelMapping(), &mapping))
	assert.Equal(t, map[string]string{"other": "real-other"}, mapping, "an untouched mapping must survive")
}

func TestAddAbilityRejectsMissingChannelAndGroup(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "ability-group", Key: "k", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)

	_, err := AddAbility("m", 999999, "default", "", 1)
	assert.ErrorIs(t, err, ErrAbilityChannelNotFound)
	_, err = AddAbility("m", channel.Id, "vip", "", 1)
	assert.ErrorIs(t, err, ErrAbilityGroupNotFound)
	_, err = AddAbility("m", channel.Id, "default", "", 0)
	assert.ErrorIs(t, err, ErrAbilityPriorityRange)
	_, err = AddAbility("m", channel.Id, "default", "", 1000)
	assert.ErrorIs(t, err, ErrAbilityPriorityRange)
}

// [FORK] 删一条供应关系：模型名从 channels.models 里摘掉，abilities 行随之消失。
func TestDeleteAbilityRemovesModelFromChannel(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{
		Name: "ability-del", Key: "k", Models: "keep-me,drop-me", Group: "default",
		Status: common.ChannelStatusEnabled, ModelMapping: common.GetPointer(`{"drop-me":"real-drop"}`),
	}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	require.NoError(t, DeleteAbility("drop-me", channel.Id, ""))

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"keep-me"}, stored.GetModels())
	// 映射清空后写法是空串（与渠道接入清空 model_mapping 的口径一致），不是 "{}"
	assert.Empty(t, stored.GetModelMapping(), "the mapping of a removed model must go too")

	var count int64
	require.NoError(t, DB.Model(&Ability{}).Where("model = ? AND channel_id = ?", "drop-me", channel.Id).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, DB.Model(&Ability{}).Where("model = ? AND channel_id = ?", "keep-me", channel.Id).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestDeleteAbilityRejectsMissingRelation(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "ability-del-missing", Key: "k", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	assert.ErrorIs(t, DeleteAbility("other", channel.Id, "default"), ErrAbilityPriorityNotFound)
	assert.ErrorIs(t, DeleteAbility("m", 999999, "default"), ErrAbilityChannelNotFound)
}

// [FORK] 回归：abilities 行缺失（重建的中间态）时，DELETE 仍以 channels.models 为权威。
// 原生同名只停供，models 逐字不变（重新绑定的依据还在），选路立即不再派单。
func TestDeleteAbilityRemovesModelWhenAbilityRowMissing(t *testing.T) {
	useScheduledChannelDatabase(t)
	previousMemoryCache := common.MemoryCacheEnabled
	t.Cleanup(func() { common.MemoryCacheEnabled = previousMemoryCache })
	common.MemoryCacheEnabled = true

	channel := &Channel{Name: "ability-del-orphan", Key: "k", Models: "keep-me,drop-me", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	InitChannelCache()

	// 模拟 UpdateAbilities / FixAbility 的中间态：abilities 行已删，channels.models 未改。
	require.NoError(t, DB.Where("channel_id = ? AND model = ?", channel.Id, "drop-me").Delete(&Ability{}).Error)

	require.NoError(t, DeleteAbility("drop-me", channel.Id, "default"))

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	// [FORK] 原生同名只停供，models 逐字不变（重新绑定的依据还在）。
	assert.Equal(t, []string{"keep-me", "drop-me"}, stored.GetModels())
	assert.True(t, isModelSuppressed(suppressedSetOf(stored), "drop-me"))

	InitChannelCache()
	picked, err := GetRandomSatisfiedChannel("default", "drop-me", 0, nil)
	require.NoError(t, err)
	assert.Nil(t, picked, "the suppressed relation must no longer be routable")
}

// [FORK] 回归：abilities 里有一条孤儿行、但 channels.models 没有该模型时，新增不能被
// 「已有关系」挡住（存在性以 channels.models 为准）。
func TestAddAbilityIgnoresOrphanAbilityRow(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "ability-add-orphan", Key: "k", Models: "other-model", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)
	orphanPriority := int64(5)
	require.NoError(t, DB.Create(&Ability{Group: "default", Model: "ghost-model", ChannelId: channel.Id, Enabled: true, Priority: &orphanPriority}).Error)

	_, err := AddAbility("ghost-model", channel.Id, "default", "", 2)
	require.NoError(t, err)

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Contains(t, stored.GetModels(), "ghost-model")
	var row Ability
	require.NoError(t, DB.Where(commonGroupCol+" = ? AND model = ? AND channel_id = ?", "default", "ghost-model", channel.Id).First(&row).Error)
	require.NotNil(t, row.Priority)
	assert.Equal(t, int64(2), *row.Priority)
}

// [FORK] 回归：channels.group 带空白 token（"default, vip"）时，三个写接口都按渠道
// 原始 token 定位同一条关系，且 model 首尾空白被归一化。
func TestAbilityWritesResolvePaddedGroupToken(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "ability-multi-group", Key: "k", Group: "default, vip", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)

	_, err := AddAbility(" vip-model ", channel.Id, "vip", "", 2)
	require.NoError(t, err)
	// abilities 行的 group 是 channels.group 的原始 token，不是 trim 过的 "vip"。
	var added Ability
	require.NoError(t, DB.Where(commonGroupCol+" = ? AND model = ? AND channel_id = ?", " vip", "vip-model", channel.Id).First(&added).Error)

	require.NoError(t, UpdateAbilityPriority("vip-model", channel.Id, "vip", 6))
	var updated Ability
	require.NoError(t, DB.Where(commonGroupCol+" = ? AND model = ? AND channel_id = ?", " vip", "vip-model", channel.Id).First(&updated).Error)
	require.NotNil(t, updated.Priority)
	assert.Equal(t, int64(6), *updated.Priority)

	// models 是渠道级列，两个 group 都拿到了这一行（既定边界）。
	var count int64
	require.NoError(t, DB.Model(&Ability{}).Where("model = ? AND channel_id = ?", "vip-model", channel.Id).Count(&count).Error)
	assert.Equal(t, int64(2), count)

	require.NoError(t, DeleteAbility("vip-model", channel.Id, "vip"))
	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	// [FORK] 原生同名只停供：models 不变、abilities 行仍在。
	assert.Contains(t, stored.GetModels(), "vip-model")
	assert.True(t, isModelSuppressed(suppressedSetOf(stored), "vip-model"))
	require.NoError(t, DB.Model(&Ability{}).Where("model = ? AND channel_id = ?", "vip-model", channel.Id).Count(&count).Error)
	assert.Equal(t, int64(2), count)
}

// [FORK] 写后选路立即看到新供应关系（缓存路径的候选来自 channels.models）。
func TestAddAbilityIsRoutableAfterCacheRefresh(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "ability-route", Key: "k", Models: "landing-model", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	InitChannelCache()

	picked, err := GetRandomSatisfiedChannel("default", "brand-new-model", 0, nil)
	require.NoError(t, err)
	assert.Nil(t, picked, "the channel does not supply the model yet")

	_, err = AddAbility("brand-new-model", channel.Id, "default", "", 1)
	require.NoError(t, err)
	InitChannelCache()

	picked, err = GetRandomSatisfiedChannel("default", "brand-new-model", 0, nil)
	require.NoError(t, err)
	require.NotNil(t, picked)
	assert.Equal(t, channel.Id, picked.Id)
}

func TestAddAbilityBumpsChannelsRevision(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "ability-bump", Key: "k", Models: "bump-base", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)

	before := channelsRevision(t)
	_, err := AddAbility("bump-new", channel.Id, "default", "", 1)
	require.NoError(t, err)
	assert.NotEqual(t, before, channelsRevision(t))
}

// [FORK] 原生同名解除：只写停供，channels.models 与 abilities 行逐字不变。
func TestDeleteAbilitySuppressesNativeSameName(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "delete-native", Key: "k", Models: "ddd", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	require.NoError(t, DeleteAbility("ddd", channel.Id, "default"))

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Equal(t, "ddd", stored.Models, "the upstream model stays in channels.models")
	assert.Contains(t, suppressedSetOf(stored), "ddd")

	var count int64
	require.NoError(t, DB.Model(&Ability{}).Where("channel_id = ? AND model = ?", channel.Id, "ddd").Count(&count).Error)
	assert.EqualValues(t, 1, count, "the ability row is not rebuilt away")
}

// [FORK] 别名解除：照旧从 channels.models 摘除并清 mapping 键，不写停供。
//
// 直接构造别名形态（models 含 pm-1 与 test1、mapping 有 pm-1→test1）：不能借道
// AddAbility —— pm-1 已在 models 里时它会走幂等分支，不再写 mapping。
func TestDeleteAbilityRemovesAliasFromModels(t *testing.T) {
	useScheduledChannelDatabase(t)
	mappingJSON := `{"pm-1":"test1"}`
	channel := &Channel{
		Name: "delete-alias", Key: "k", Models: "pm-1,test1", Group: "default",
		Status: common.ChannelStatusEnabled, ModelMapping: &mappingJSON,
	}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	require.NoError(t, DeleteAbility("pm-1", channel.Id, "default"))

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.NotContains(t, stored.GetModels(), "pm-1")
	assert.Contains(t, stored.GetModels(), "test1")
	assert.Empty(t, suppressedSetOf(stored), "alias removal does not touch the suppression list")
	// 清空后 GetModelMapping() 是空串（不是 "{}"），不能再 UnmarshalJsonStr —— 直接比字面量。
	assert.NotContains(t, stored.GetModelMapping(), "pm-1")
}

// [FORK] 绑定时关系已存在、但优先级从未设置过（channels.priority 默认 0 → 界面 999）：
// 这次绑定就应当按请求值落库（界面默认 1 → 库值 999），否则绑定完仍显示「最不优先」。
func TestAddAbilitySetsPriorityWhenStoredPriorityIsUnset(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "ability-unset", Key: "k", Models: "dup-model", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	var before Ability
	require.NoError(t, DB.Where(commonGroupCol+" = ? AND model = ? AND channel_id = ?", "default", "dup-model", channel.Id).First(&before).Error)
	require.True(t, before.Priority == nil || *before.Priority <= 0, "fixture must start unset")

	binding, err := AddAbility("dup-model", channel.Id, "default", "", 999)
	require.NoError(t, err)
	assert.Equal(t, int64(999), binding.Priority, "an unset priority takes the requested value, so it is reported back")

	var row Ability
	require.NoError(t, DB.Where(commonGroupCol+" = ? AND model = ? AND channel_id = ?", "default", "dup-model", channel.Id).First(&row).Error)
	require.NotNil(t, row.Priority)
	assert.Equal(t, int64(999), *row.Priority, "an unset priority takes the requested value (UI 1)")
}

// [FORK] 幂等分支不能吞掉调用方给的 upstream_model：新建态重绑时用户显式选了另一条
// 上游（别名目标），静默保留旧映射会让「选了 test2、刷新后仍是 test1」，接口还回 200。
func TestAddAbilityAppliesUpstreamModelWhenRelationExists(t *testing.T) {
	useScheduledChannelDatabase(t)
	mappingJSON := `{"pm-1":"test1"}`
	channel := &Channel{
		Name: "ability-rebind-alias", Key: "k", Models: "pm-1,test1,test2", Group: "default",
		Status: common.ChannelStatusEnabled, ModelMapping: &mappingJSON,
	}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	binding, err := AddAbility("pm-1", channel.Id, "default", "test2", 999)
	require.NoError(t, err)
	assert.Equal(t, "test2", binding.UpstreamModel, "the binding reports the alias target that actually landed")

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	var mapping map[string]string
	require.NoError(t, common.UnmarshalJsonStr(stored.GetModelMapping(), &mapping))
	assert.Equal(t, "test2", mapping["pm-1"], "the requested upstream must win")
	assert.Contains(t, stored.GetModels(), "pm-1", "models unchanged")
}

// [FORK] 幂等分支里 upstream_model 传空 = 直连同名：不能删掉管理员在渠道接入里配的映射。
func TestAddAbilityKeepsMappingWhenRelationExistsWithoutUpstream(t *testing.T) {
	useScheduledChannelDatabase(t)
	mappingJSON := `{"pm-1":"test1"}`
	channel := &Channel{
		Name: "ability-rebind-keep", Key: "k", Models: "pm-1,test1", Group: "default",
		Status: common.ChannelStatusEnabled, ModelMapping: &mappingJSON,
	}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	binding, err := AddAbility("pm-1", channel.Id, "default", "", 999)
	require.NoError(t, err)
	assert.Equal(t, "test1", binding.UpstreamModel, "an empty upstream_model keeps the stored alias, so it is reported back")

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	var mapping map[string]string
	require.NoError(t, common.UnmarshalJsonStr(stored.GetModelMapping(), &mapping))
	assert.Equal(t, "test1", mapping["pm-1"], "empty upstream_model must not touch the mapping")
}

// [FORK] 回归：停供标记在模型被「渠道接入」移出 channels.models 后不会自动清理。
// 上架页重新添加这条关系时走新建分支，必须同样清掉残留标记，否则接口回 200、
// 选路却永远不派给这个渠道（缓存与 DB 两条路径都被过滤）。
func TestAddAbilityClearsStaleSuppressionWhenModelWasRemovedFromChannel(t *testing.T) {
	useScheduledChannelDatabase(t)
	previousMemoryCache := common.MemoryCacheEnabled
	t.Cleanup(func() { common.MemoryCacheEnabled = previousMemoryCache })

	channel := &Channel{Name: "ability-readd", Key: "k", Models: "kept-model", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	// 残留状态：该模型曾经停供，随后在渠道接入里被从 models 移除。
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, channel, "readded-model")
	}))

	_, err := AddAbility("readded-model", channel.Id, "default", "", 1)
	require.NoError(t, err)

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Contains(t, stored.GetModels(), "readded-model")
	assert.NotContains(t, suppressedSetOf(stored), "readded-model", "re-adding a relation clears the stale suppression")

	common.MemoryCacheEnabled = true
	InitChannelCache()
	picked, err := GetRandomSatisfiedChannel("default", "readded-model", 0, nil)
	require.NoError(t, err)
	require.NotNil(t, picked, "the cache path must route the re-added relation")
	assert.Equal(t, channel.Id, picked.Id)

	common.MemoryCacheEnabled = false
	picked, err = GetRandomSatisfiedChannel("default", "readded-model", 0, nil)
	require.NoError(t, err)
	require.NotNil(t, picked, "the DB path must route the re-added relation")
	assert.Equal(t, channel.Id, picked.Id)
}

// [FORK] 幂等分支：调用方显式选了「直连同名」上游时，旧别名映射必须删掉，
// 否则接口回 200 而请求继续被路由到旧目标。
func TestAddAbilityExplicitSameNameUpstreamClearsAliasMapping(t *testing.T) {
	useScheduledChannelDatabase(t)
	mappingJSON := `{"pm-1":"test1"}`
	channel := &Channel{
		Name: "ability-direct-same", Key: "k", Models: "pm-1,test1", Group: "default",
		Status: common.ChannelStatusEnabled, ModelMapping: &mappingJSON,
	}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	binding, err := AddAbility("pm-1", channel.Id, "default", "pm-1", 1)
	require.NoError(t, err)
	assert.Equal(t, "pm-1", binding.UpstreamModel, "an explicit same-name upstream is reported as a direct route")

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	var mapping map[string]string
	raw := stored.GetModelMapping()
	if raw != "" {
		require.NoError(t, common.UnmarshalJsonStr(raw, &mapping))
	}
	_, kept := mapping["pm-1"]
	assert.False(t, kept, "an explicit same-name upstream removes the alias key")
	assert.Contains(t, stored.GetModels(), "pm-1")
}

// [FORK] 回归：channels.models 已有该模型但 abilities 行缺失（重建中间态）时，
// 幂等分支不能只回 200。缓存关闭时选路只读 abilities，必须补齐那一行。
// 补建出来的行优先永远是 UpdateAbilities 写的 channels.priority，不是历史上设置过的
// 单条值：渠道 priority 非 0 时也必须按请求值落库并如实回显。
func TestAddAbilityRebuildsMissingAbilityRow(t *testing.T) {
	useScheduledChannelDatabase(t)
	previousMemoryCache := common.MemoryCacheEnabled
	t.Cleanup(func() { common.MemoryCacheEnabled = previousMemoryCache })
	common.MemoryCacheEnabled = false

	channelPriority := int64(5)
	channel := &Channel{Name: "ability-orphan-row", Key: "k", Models: "orphan-target", Group: "default", Status: common.ChannelStatusEnabled, Priority: &channelPriority}
	require.NoError(t, DB.Create(channel).Error)

	binding, err := AddAbility("orphan-target", channel.Id, "default", "", 4)
	require.NoError(t, err)
	assert.Equal(t, int64(4), binding.Priority, "a rebuilt row reports the requested priority")

	var row Ability
	require.NoError(t, DB.Where(commonGroupCol+" = ? AND model = ? AND channel_id = ?", "default", "orphan-target", channel.Id).First(&row).Error)
	require.NotNil(t, row.Priority)
	assert.Equal(t, int64(4), *row.Priority, "a rebuilt row has no stored priority of its own, so the request wins")
	assert.True(t, row.Enabled)

	picked, err := GetChannel("default", "orphan-target", 0, nil)
	require.NoError(t, err)
	require.NotNil(t, picked, "the DB path must route once abilities are rebuilt")
	assert.Equal(t, channel.Id, picked.Id)
}
