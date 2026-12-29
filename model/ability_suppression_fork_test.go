package model

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// [FORK] other_info 的形态矩阵：只有「suppressed_models 是对象」才认停供，
// 其余（空串 / NULL / 非法 JSON / 标量 / 旧数组）一律视为无停供 —— 宁可多供。
func TestSuppressedSetOfShapes(t *testing.T) {
	cases := []struct {
		raw      string
		expected []string
	}{
		{``, nil},
		{`{broken json`, nil},
		{`{"status_reason":"x"}`, nil},
		{`{"suppressed_models":"ddd"}`, nil},
		{`{"suppressed_models":["ddd"]}`, nil},
		{`{"suppressed_models":[1,2]}`, nil},
		{`{"suppressed_models":{}}`, nil},
		{`{"suppressed_models":{"ddd":true}}`, []string{"ddd"}},
		{`{"status_reason":"x","suppressed_models":{"ddd":true,"gpt-4o":true}}`, []string{"ddd", "gpt-4o"}},
	}
	for _, tc := range cases {
		got := suppressedSetOf(&Channel{OtherInfo: tc.raw})
		assert.Len(t, got, len(tc.expected), tc.raw)
		for _, name := range tc.expected {
			assert.Contains(t, got, name, tc.raw)
		}
	}
}

func TestSuppressAndRestoreAreIdempotent(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "suppress-idem", Key: "k", Models: "ddd", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, channel, "ddd")
	}))
	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Contains(t, suppressedSetOf(stored), "ddd")

	// 再停一次不报错、不重复
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, channel, "ddd")
	}))
	stored, err = GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Len(t, suppressedSetOf(stored), 1)

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return RestoreModelTx(tx, channel, "ddd")
	}))
	stored, err = GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Empty(t, suppressedSetOf(stored))
}

// channels.models 里带空格的名字（" a, b"）与 trim 后的名字必须命中同一条停供。
func TestSuppressionTrimsModelNames(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "suppress-space", Key: "k", Models: " ddd ,other", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, channel, "ddd")
	}))
	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	// 写进去的是 trim 过的名字
	assert.Contains(t, suppressedSetOf(stored), "ddd")
	// 读侧无论传原始带空格的还是 trim 过的都命中
	assert.True(t, isModelSuppressed(suppressedSetOf(stored), "ddd"))
	assert.True(t, isModelSuppressed(suppressedSetOf(stored), " ddd "))
}

// 写入必须保留 other_info 里别的键（status_reason / status_time / balance_detail）。
func TestSuppressPreservesExistingOtherInfoKeys(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{
		Name: "suppress-preserve", Key: "k", Models: "ddd", Group: "default",
		Status:    common.ChannelStatusEnabled,
		OtherInfo: `{"status_reason":"quota","status_time":123,"balance_detail":{"x":1}}`,
	}
	require.NoError(t, DB.Create(channel).Error)

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, channel, "ddd")
	}))

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	info := stored.GetOtherInfo()
	assert.Equal(t, "quota", info["status_reason"])
	assert.EqualValues(t, 123, info["status_time"])
	assert.NotNil(t, info["balance_detail"])
	// 落库形态必须是对象，否则 BFF 的文本 ? 查询命不中（§9-2）
	assert.Contains(t, stored.OtherInfo, `"suppressed_models":{"ddd":true}`)
}

// other_info 是非法 JSON 时写入不能把它整个丢掉，也不能 panic。
func TestSuppressOnCorruptOtherInfo(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "suppress-corrupt", Key: "k", Models: "ddd", Group: "default", Status: common.ChannelStatusEnabled, OtherInfo: `{broken`}
	require.NoError(t, DB.Create(channel).Error)

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, channel, "ddd")
	}))

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Contains(t, suppressedSetOf(stored), "ddd", "corrupt other_info is replaced, not kept")
}

// 停供后该渠道不能出现在选路候选里；同名的另一个渠道不受影响。
func TestInitChannelCacheSkipsSuppressedModel(t *testing.T) {
	useScheduledChannelDatabase(t)
	suppressed := &Channel{Name: "ch-suppressed", Key: "k1", Models: "ddd", Group: "default", Status: common.ChannelStatusEnabled}
	other := &Channel{Name: "ch-other", Key: "k2", Models: "ddd", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(suppressed).Error)
	require.NoError(t, DB.Create(other).Error)
	require.NoError(t, suppressed.AddAbilities(nil))
	require.NoError(t, other.AddAbilities(nil))
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, suppressed, "ddd")
	}))

	previousMemoryCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() {
		common.MemoryCacheEnabled = previousMemoryCache
		InitChannelCache()
	})
	InitChannelCache()

	assert.False(t, IsChannelEnabledForGroupModel("default", "ddd", suppressed.Id))
	assert.True(t, IsChannelEnabledForGroupModel("default", "ddd", other.Id))
	// [FORK] 缓存关闭时这条判定同样要过滤停供：会话亲和与 WebSocket 锁定渠道的校验
	// 都走它，漏过滤等于停供可被绕过（abilities 行仍在，所以只看 abilities 会返回 true）。
	common.MemoryCacheEnabled = false
	assert.False(t, IsChannelEnabledForGroupModel("default", "ddd", suppressed.Id), "DB mode must filter the suppression too")
	assert.True(t, IsChannelEnabledForGroupModel("default", "ddd", other.Id))
	// abilities 行仍在：停供不是删除关系
	var count int64
	require.NoError(t, DB.Model(&Ability{}).Where("channel_id = ? AND model = ?", suppressed.Id, "ddd").Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

// [FORK] 内存缓存关闭时选路走 GetChannel（DB 路径），停供必须同样生效 —— 否则同一个
// 开关（MEMORY_CACHE_ENABLED）会让停供静默失效。
func TestGetChannelSkipsSuppressedModel(t *testing.T) {
	useScheduledChannelDatabase(t)
	suppressed := &Channel{Name: "db-suppressed", Key: "k1", Models: "ddd", Group: "default", Status: common.ChannelStatusEnabled}
	other := &Channel{Name: "db-other", Key: "k2", Models: "ddd", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(suppressed).Error)
	require.NoError(t, DB.Create(other).Error)
	require.NoError(t, suppressed.AddAbilities(nil))
	require.NoError(t, other.AddAbilities(nil))
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, suppressed, "ddd")
	}))

	picked, err := GetChannel("default", "ddd", 0, nil)
	require.NoError(t, err)
	require.NotNil(t, picked)
	assert.Equal(t, other.Id, picked.Id, "only the channel that still supplies the model is eligible")
}

// [FORK] 删平台模型：原生同名渠道写停供且保留 status_reason；UpdatedChannels 必须 > 0
// （否则 model_meta.go 的 after-commit 刷新不执行，停供要等 60 秒定时同步）。
func TestDeleteModelMetadataSuppressesNativeAndKeepsOtherInfo(t *testing.T) {
	useScheduledChannelDatabase(t)
	// useScheduledChannelDatabase 只迁移 Channel / Ability / SystemTask 三张表，
	// 而 Model.Insert 与 DeleteModelMetadata 会碰 options（metadata_sync_lock 锚点）
	// 与 vendors（validateModelVendor）。缺表会直接报 "no such table"，不是逻辑失败。
	require.NoError(t, DB.AutoMigrate(&Model{}, &Option{}, &Vendor{}))
	record := Model{ModelName: "shared-name", NameRule: NameRuleExact, Status: 1}
	require.NoError(t, record.Insert())
	channel := &Channel{
		Name: "meta-native", Key: "k", Models: "shared-name", Group: "default",
		Status:    common.ChannelStatusEnabled,
		OtherInfo: `{"status_reason":"quota","status_time":123}`,
	}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	result, err := DeleteModelMetadata([]int{record.Id}, true, false)
	require.NoError(t, err)
	assert.Equal(t, 1, result.DeletedCount)
	assert.EqualValues(t, 1, result.UpdatedChannels, "the native branch must count as an updated channel")

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Equal(t, "shared-name", stored.Models, "the upstream model stays")
	assert.Contains(t, suppressedSetOf(stored), "shared-name")
	info := stored.GetOtherInfo()
	assert.Equal(t, "quota", info["status_reason"], "other_info keys survive the suppression write")
	assert.EqualValues(t, 123, info["status_time"])
}

// [FORK] 回归：显式别名映射（models + model_mapping 同时提交）就是一条显式供给关系，
// 即使模型名与平台模型相同也不能停供。渠道复制走 Insert，带着同一份映射，副本必须仍可路由。
func TestChannelInsertKeepsExplicitAliasSupplies(t *testing.T) {
	useScheduledChannelDatabase(t)
	require.NoError(t, DB.AutoMigrate(&Model{}, &Option{}))
	require.NoError(t, (&Model{ModelName: "alias-listed", Status: 1}).Insert())
	require.NoError(t, (&Model{ModelName: "native-listed", Status: 1}).Insert())

	mapping := `{"alias-listed":"upstream-real"}`
	channel := &Channel{
		Name: "explicit-alias-insert", Key: "k", Models: "alias-listed,native-listed", Group: "default",
		Status: common.ChannelStatusEnabled, ModelMapping: &mapping,
	}
	require.NoError(t, channel.Insert())

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	suppressed := suppressedSetOf(stored)
	assert.NotContains(t, suppressed, "alias-listed", "an explicit alias mapping is a deliberate supply relation")
	assert.Contains(t, suppressed, "native-listed", "a same-name model without a mapping is still suppressed")

	// 副本同样带显式映射，Insert 后同名的别名不能被停供。
	clone := *stored
	clone.Id = 0
	clone.Name = "explicit-alias-copy"
	require.NoError(t, clone.Insert())
	copied, err := GetChannelById(clone.Id, false)
	require.NoError(t, err)
	assert.NotContains(t, suppressedSetOf(copied), "alias-listed", "a copy of an explicitly bound channel keeps its supply")
}

// [FORK] 回归：编辑渠道时新增的名字若同时配了显式别名映射，按显式供给处理，不停供。
func TestChannelUpdateKeepsNewlyAddedExplicitAliasSupplies(t *testing.T) {
	useScheduledChannelDatabase(t)
	require.NoError(t, DB.AutoMigrate(&Model{}, &Option{}))
	require.NoError(t, (&Model{ModelName: "update-alias-listed", Status: 1}).Insert())
	require.NoError(t, (&Model{ModelName: "update-native-listed", Status: 1}).Insert())

	channel := &Channel{Name: "update-alias", Key: "k", Models: "kept", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	edited, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	edited.Models = "kept,update-alias-listed,update-native-listed"
	mapping := `{"update-alias-listed":"upstream-real"}`
	edited.ModelMapping = &mapping
	require.NoError(t, edited.Update())

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	suppressed := suppressedSetOf(stored)
	assert.NotContains(t, suppressed, "update-alias-listed", "an explicitly mapped name is not an accidental same-name supply")
	assert.Contains(t, suppressed, "update-native-listed")
}

// [FORK] 回归：PUT /api/channel 系路径不再整列丢弃请求里的 other_info，但停供清单只能由
// 本 fork 的写路径改，请求里的同名键不生效。
func TestChannelUpdateMergesRequestedOtherInfo(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{
		Name: "merge-other-info", Key: "k", Models: "ddd", Group: "default",
		Status: common.ChannelStatusEnabled, OtherInfo: `{"status_reason":"quota","keep":"old"}`,
	}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, channel, "ddd")
	}))

	edited := &Channel{
		Id: channel.Id, Name: "merge-other-info-renamed",
		OtherInfo: `{"status_reason":"manual","added":1,"suppressed_models":{"other":true}}`,
	}
	require.NoError(t, edited.Update())

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	info := stored.GetOtherInfo()
	assert.Equal(t, "manual", info["status_reason"], "request keys are applied")
	assert.EqualValues(t, 1, info["added"])
	assert.Equal(t, "old", info["keep"], "keys absent from the request survive")
	suppressed, ok := info[SuppressedModelsKey].(map[string]any)
	require.True(t, ok, "the stored suppression list must survive")
	assert.Equal(t, map[string]any{"ddd": true}, suppressed, "the request cannot add or replace suppression entries")
}

// [FORK] 新建渠道：与已有平台模型同名的上游模型自动进停供清单，渠道的 models 不变。
// 供应关系只应由上架页显式绑定建立，新渠道不因同名而自动加入。
func TestChannelInsertSuppressesListedModels(t *testing.T) {
	useScheduledChannelDatabase(t)
	require.NoError(t, DB.AutoMigrate(&Model{}, &Option{}))
	require.NoError(t, (&Model{ModelName: "shared-name", Status: 1}).Insert())
	require.NoError(t, (&Model{ModelName: "pre-", NameRule: NameRulePrefix, Status: 1}).Insert())

	channel := &Channel{Name: "auto-suppress-insert", Key: "k", Models: "shared-name,pre-fix,unlisted", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, channel.Insert())

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Equal(t, "shared-name,pre-fix,unlisted", stored.Models, "models unchanged")
	suppressed := suppressedSetOf(stored)
	assert.Contains(t, suppressed, "shared-name")
	assert.Contains(t, suppressed, "pre-fix", "a prefix rule covers the model too")
	assert.NotContains(t, suppressed, "unlisted")
}

// [FORK] 编辑渠道：只有本次新增的名字进停供；已有行（含手工解除过的）不被重新停供。
func TestChannelUpdateSuppressesOnlyNewlyAddedListedModels(t *testing.T) {
	useScheduledChannelDatabase(t)
	require.NoError(t, DB.AutoMigrate(&Model{}, &Option{}))
	require.NoError(t, (&Model{ModelName: "newly-listed", Status: 1}).Insert())

	channel := &Channel{Name: "auto-suppress-update", Key: "k", Models: "kept", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	updated, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	updated.Models = "kept,newly-listed"
	require.NoError(t, updated.Update())

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Contains(t, suppressedSetOf(stored), "newly-listed")
	assert.NotContains(t, suppressedSetOf(stored), "kept")

	// 绑定过的名字再保存渠道（models 未变）不能被重新停供
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, stored, "kept")
	}))
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return RestoreModelTx(tx, stored, "kept")
	}))
	again, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	again.Models = "kept,newly-listed"
	require.NoError(t, again.Update())
	stored, err = GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.NotContains(t, suppressedSetOf(stored), "kept", "an unchanged name is not re-suppressed")
}

// [FORK] 回归：按 tag 批量改模型清单不走 Channel.Update()，新增的同名模型同样要进停供
// 清单，否则「批量编辑」会把一条从未被绑定过的渠道变成已有平台模型的供给来源。
func TestEditChannelByTagSuppressesNewlyAddedListedModels(t *testing.T) {
	useScheduledChannelDatabase(t)
	require.NoError(t, DB.AutoMigrate(&Model{}))
	require.NoError(t, DB.Create(&Model{ModelName: "batch-listed", Status: 1}).Error)

	for _, name := range []string{"batch-tag-1", "batch-tag-2"} {
		channel := &Channel{Name: name, Key: "k", Models: "kept", Group: "default", Status: common.ChannelStatusEnabled, Tag: common.GetPointer("fork-tag-suppress")}
		require.NoError(t, DB.Create(channel).Error)
		require.NoError(t, channel.AddAbilities(nil))
	}

	models := "kept,batch-listed"
	require.NoError(t, EditChannelByTag("fork-tag-suppress", nil, nil, &models, nil, nil, nil, nil, nil))

	channels, err := GetChannelsByTag("fork-tag-suppress", false, false)
	require.NoError(t, err)
	require.Len(t, channels, 2)
	for _, channel := range channels {
		assert.Equal(t, "kept,batch-listed", channel.Models, "models are written as requested")
		assert.Contains(t, suppressedSetOf(channel), "batch-listed", channel.Name)
		assert.NotContains(t, suppressedSetOf(channel), "kept", "an unchanged name is not re-suppressed")
	}
}

// [FORK] 回归：渠道行写入与停供写入同事务。停供写入失败时渠道的新 models 不能已经落库，
// 否则接口报错而渠道已经在供一个从未绑定过的同名上游模型。失败用 GORM 回调注入：
// 命中只写 other_info 的 UPDATE（停供写路径），不碰渠道行本身。
func TestChannelUpdateRollsBackRowWhenSuppressionWriteFails(t *testing.T) {
	useScheduledChannelDatabase(t)
	require.NoError(t, DB.AutoMigrate(&Model{}))
	require.NoError(t, DB.Create(&Model{ModelName: "listed-on-update", Status: 1}).Error)

	channel := &Channel{Name: "update-atomic", Key: "k", Models: "kept", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("fork:fail_suppression_write", func(tx *gorm.DB) {
		if columns, ok := tx.Statement.Dest.(map[string]any); ok {
			if _, writesOtherInfo := columns["other_info"]; writesOtherInfo {
				_ = tx.AddError(errors.New("injected suppression write failure"))
			}
		}
	}))
	t.Cleanup(func() { DB.Callback().Update().Remove("fork:fail_suppression_write") })

	edited, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	edited.Models = "kept,listed-on-update"
	require.Error(t, edited.Update())

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Equal(t, "kept", stored.Models, "the channel row rolls back with the failed suppression write")
	assert.NotContains(t, suppressedSetOf(stored), "listed-on-update")
}

// [FORK] other_info 是合法 JSON 字面量 null 时，GetOtherInfo() 返回 nil map（不报错），
// 直接赋值会 panic。写入必须把 nil 换成空 map —— 这是必然踩到的形态：该列可被
// 直连 / 脚本直接写成 "null"。
func TestSuppressOnJSONNullOtherInfo(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "suppress-null", Key: "k", Models: "ddd", Group: "default", Status: common.ChannelStatusEnabled, OtherInfo: `null`}
	require.NoError(t, DB.Create(channel).Error)
	require.Nil(t, channel.GetOtherInfo(), "fixture must reproduce the nil-map shape")

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, channel, "ddd")
	}))

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Contains(t, suppressedSetOf(stored), "ddd")
}

// 同一形态下的清除也不能 panic（nil map 上 delete 本身安全，但整条路径要一起验）。
func TestRestoreOnJSONNullOtherInfo(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{Name: "suppress-null-restore", Key: "k", Models: "ddd", Group: "default", Status: common.ChannelStatusEnabled, OtherInfo: `null`}
	require.NoError(t, DB.Create(channel).Error)

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return RestoreModelTx(tx, channel, "ddd")
	}))
}

// [FORK] 回归：并发绑定不能被误判成「本次新增」而静默停供。保存渠道与上架页绑定
// 可能同时发生：旧 models 若在事务外读，绑定刚写进去的模型会被当成本次新增写进停供
// 清单（接口回 200、选路不再派单）。这里用查询回调把「并发绑定」精确插在那次读取之后。
func TestChannelUpdateKeepsConcurrentlyBoundModel(t *testing.T) {
	useScheduledChannelDatabase(t)
	require.NoError(t, DB.AutoMigrate(&Model{}))
	require.NoError(t, DB.Create(&Model{ModelName: "bound-during-save", Status: 1}).Error)

	channel := &Channel{Name: "concurrent-bind", Key: "k", Models: "kept", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	payload, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	payload.Models = "kept,bound-during-save"

	bound := false
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register("fork:bind_concurrently", func(tx *gorm.DB) {
		// 只插在「事务外读渠道行」之后：事务内的读取由 tx 持有，写不进去；
		// 回调只跑一次，避免绑定自己的查询再次触发。
		if bound || !strings.HasSuffix(tx.Statement.Table, "channels") {
			return
		}
		if _, inTx := tx.Statement.ConnPool.(*sql.Tx); inTx {
			return
		}
		bound = true
		if _, err := AddAbility("bound-during-save", channel.Id, "default", "", 1); err != nil {
			_ = tx.AddError(err)
		}
	}))
	t.Cleanup(func() { DB.Callback().Query().Remove("fork:bind_concurrently") })

	require.NoError(t, payload.Update())
	require.True(t, bound, "the fixture must have injected the concurrent binding")

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Equal(t, "kept,bound-during-save", stored.Models)
	assert.NotContains(t, suppressedSetOf(stored), "bound-during-save", "a model bound while the edit was in flight stays supplied")
}

// [FORK] 回归：一次携带旧 other_info 的渠道保存不得抹掉已写入的停供清单。
// 外部脚本 / 前端整包回传详情对象时，请求里的 other_info 是保存前的快照；
// 停供清单是服务端状态，只能由本 fork 的写路径改。
func TestChannelUpdateKeepsStoredSuppressionWhenRequestOtherInfoIsStale(t *testing.T) {
	useScheduledChannelDatabase(t)
	channel := &Channel{
		Name: "stale-other-info", Key: "k", Models: "ddd", Group: "default",
		Status: common.ChannelStatusEnabled, OtherInfo: `{"status_reason":"quota"}`,
	}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return SuppressModelTx(tx, channel, "ddd")
	}))

	// 请求体里带的是写入停供之前的快照。
	edited := &Channel{
		Id: channel.Id, Name: channel.Name, Key: channel.Key, Models: "ddd", Group: "default",
		Status: common.ChannelStatusEnabled, OtherInfo: `{"status_reason":"quota"}`,
	}
	require.NoError(t, edited.Update())

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Contains(t, suppressedSetOf(stored), "ddd", "a save with a stale other_info must not drop the suppression")
	assert.Equal(t, "quota", stored.GetOtherInfo()["status_reason"])
}

// [FORK] 回归：渠道编辑一律只回传要改的字段，status 更是被 UpdateChannel 整个拒收，
// 所以重建 abilities 必须读库里生效的行。读请求体会把该渠道的供应关系全部写成
// enabled=false（status 零值）、并把沿袭渠道级的 priority 清零。
func TestChannelUpdateKeepsAbilityStateOnPartialPayload(t *testing.T) {
	useScheduledChannelDatabase(t)

	priority := int64(3)
	channel := &Channel{
		Name: "partial-update", Key: "k", Models: "m1", Group: "default",
		Status: common.ChannelStatusEnabled, Priority: &priority,
	}
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, channel.AddAbilities(nil))

	// 前端只改名字时的请求体：既没有 status，也没有 models / group / priority。
	require.NoError(t, (&Channel{Id: channel.Id, Name: "partial-update-renamed"}).Update())

	var abilities []Ability
	require.NoError(t, DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
	require.Len(t, abilities, 1, "abilities must not be dropped by a partial payload")
	assert.Equal(t, "m1", abilities[0].Model)
	assert.True(t, abilities[0].Enabled, "a channel edit must not disable the channel's supply relations")
	require.NotNil(t, abilities[0].Priority)
	assert.Equal(t, priority, *abilities[0].Priority, "a channel edit must not reset the ability priority")

	stored, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Equal(t, "partial-update-renamed", stored.Name)
	assert.Equal(t, "m1", stored.Models)
}
