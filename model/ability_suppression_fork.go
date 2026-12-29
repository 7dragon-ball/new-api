package model

import (
	"errors"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// [FORK] 供应关系的「停供」清单，存在 channels.other_info 的 suppressed_models 键里。
//
// 为什么放 other_info：它是渠道内部状态的 KV，现有写入方全部是「取一个键、改一个键、
// 写回去」，没有整列重建；而 GetOtherSettings 在解析失败时会主动把整列写成 {}，
// model_mapping 又被路由推导逻辑遍历。other_info 是唯一既不被遍历、也不会被清空的列。
//
// 值形态固定为 JSON 对象（model -> true）而不是数组：PG 的文本 `?` 操作符对对象判
// 「键是否存在」、对数组判「元素是否存在」，而数字数组 `[1,2]` 在文本 ? 下命不中，
// 停供会静默失效。对象形态的键只能是字符串，写不出数字数组。
const SuppressedModelsKey = "suppressed_models"

// [FORK] 在调用方已持有渠道行锁的事务里改写停供清单，幂等。
//
// 不能用现成的 UpdateChannelOtherInfo：它内部用全局 DB 重新读该行，而三个写入口
// （AddAbility / DeleteAbility / DeleteModelMetadata）都已在本事务里 lockForUpdate
// 住同一个渠道行，另开连接去更新这条行会自锁。行锁已串行化并发写入，所以这里
// 直接写列、不做 CAS。
func SuppressModelTx(tx *gorm.DB, channel *Channel, modelName string) error {
	return writeSuppressedTx(tx, channel, modelName, true)
}

// [FORK] 幂等清除单个模型的停供标记（重新绑定供应关系时用）。
func RestoreModelTx(tx *gorm.DB, channel *Channel, modelName string) error {
	return writeSuppressedTx(tx, channel, modelName, false)
}

func writeSuppressedTx(tx *gorm.DB, channel *Channel, modelName string, suppress bool) error {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return nil
	}
	info := channel.GetOtherInfo()
	// 整列是 JSON 字面量 null 时 GetOtherInfo() 返回 nil map 且不报错，赋值会 panic。
	// 该列可被直连 / 脚本直接写成 "null"，一律按空对象处理。
	if info == nil {
		info = make(map[string]any)
	}
	suppressed := readSuppressedMap(info)
	changed := false
	if suppress {
		if !suppressed[modelName] {
			suppressed[modelName] = true
			changed = true
		}
	} else if suppressed[modelName] {
		delete(suppressed, modelName)
		changed = true
	}
	if !changed {
		return nil
	}
	if len(suppressed) == 0 {
		delete(info, SuppressedModelsKey)
	} else {
		info[SuppressedModelsKey] = suppressed
	}
	encoded, err := common.Marshal(info)
	if err != nil {
		return err
	}
	channel.OtherInfo = string(encoded)
	return tx.Model(&Channel{}).Where("id = ?", channel.Id).Update("other_info", channel.OtherInfo).Error
}

// readSuppressedMap 只认对象形态；其余（数组 / 标量 / 缺键）一律返回空 map。
func readSuppressedMap(info map[string]any) map[string]bool {
	out := make(map[string]bool)
	raw, ok := info[SuppressedModelsKey]
	if !ok {
		return out
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return out
	}
	for name, value := range obj {
		if name == "" {
			continue
		}
		if flag, ok := value.(bool); !ok || !flag {
			continue
		}
		out[name] = true
	}
	return out
}

// [FORK] 从一行的 other_info 里解析停供集合。解析失败按「无停供」处理：
// 宁可多供，不可因脏数据停掉整条供给。
func suppressedSetOf(channel *Channel) map[string]struct{} {
	out := make(map[string]struct{})
	for name := range readSuppressedMap(channel.GetOtherInfo()) {
		out[name] = struct{}{}
	}
	return out
}

// [FORK] 按渠道 id 读一次停供集合，供「手里没有渠道行」的判定使用（缓存关闭时
// 那条 abilities 查询）。读库失败按「无停供」处理，与 suppressedSetOf 同一容错口径。
func suppressedSetByChannelId(channelId int) map[string]struct{} {
	var otherInfo string
	if err := DB.Model(&Channel{}).Where("id = ?", channelId).Pluck("other_info", &otherInfo).Error; err != nil {
		return nil
	}
	return suppressedSetOf(&Channel{OtherInfo: otherInfo})
}

// [FORK] 单个判定，供选路缓存与 DB 选路复用。集合由调用方按渠道预先解析一次
// （suppressedSetOf）：解析 other_info 是整列 JSON 反序列化，放进模型循环就是
// 「每个模型解析一遍渠道状态」。
//
// 两侧口径必须一致：写入一律存 strings.TrimSpace 后的名字，读侧也 trim 一次再比。
// channels.models 是逗号串，GetModels() 只 trim 两端、不 trim 每个元素（" a, b" 会
// 拆出 " b"），不在这里归一就会「写了停供但选路照旧供货」。
func isModelSuppressed(suppressed map[string]struct{}, modelName string) bool {
	_, ok := suppressed[strings.TrimSpace(modelName)]
	return ok
}

// [FORK] 渠道新增的模型名里，凡是命中已有平台模型元数据（含前缀 / 后缀 / 包含规则）
// 的，一律写进停供清单。
//
// 供应关系只应由上架页显式绑定建立：同名在库里是常态（本地 327 组），新渠道若只因
// 「碰巧同名」就自动成为已有平台模型的供给来源，运营看到的供应表会平白多出这个渠道，
// 而它从未被选中过。只处理**本次新增**的名字——已有名字可能正是显式绑定写进去的，
// 再次保存渠道不能把它们重新停掉。
//
// rules 由调用方预加载：批量建渠道时整批只需读一次 models 表。nil 表示库里没有平台
// 模型（单测库没迁移该表），此时没有名字会命中匹配规则。
func suppressListedModelsTx(tx *gorm.DB, channel *Channel, addedModelNames []string, rules []Model) error {
	names := make(map[string]struct{}, len(addedModelNames))
	for _, name := range addedModelNames {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			names[trimmed] = struct{}{}
		}
	}
	if len(names) == 0 {
		return nil
	}
	ordered := make([]string, 0, len(names))
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	aliases := aliasModelNamesOf(channel)
	for _, name := range ordered {
		// [FORK] 显式别名供给与「碰巧原生同名」不是一回事：管理员在建渠道 / 编辑渠道时
		// 一并提交了 models + model_mapping（渠道复制同样带着这份映射），这条供给关系
		// 本来就是显式建立的，不能因为模型名与平台模型相同就自动停供。
		if _, ok := aliases[name]; ok {
			continue
		}
		for i := range rules {
			if rules[i].MatchesName(name) {
				if err := SuppressModelTx(tx, channel, name); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}

// [FORK] 一次读出全部平台模型匹配规则。批量建渠道时逐渠道各读一遍等于把 models 表
// 全扫 N 次。
//
// 单测的 SQLite 只迁移 Channel / Ability 等少数表；生产库一定有 models。缺表时按
// 「没有平台模型」处理，不能让渠道写入因此失败。
func loadModelRules(tx *gorm.DB) ([]Model, error) {
	if !tx.Migrator().HasTable(&Model{}) {
		return nil, nil
	}
	var records []Model
	err := tx.Select("model_name", "name_rule").Find(&records).Error
	return records, err
}

// [FORK] 新建渠道 / 批量新建时算「本次新增」就是全部模型。
func SuppressListedModelsOnInsert(tx *gorm.DB, channel *Channel) error {
	models := channel.GetModels()
	if len(models) == 0 {
		return nil
	}
	rules, err := loadModelRules(tx)
	if err != nil {
		return err
	}
	return suppressListedModelsTx(tx, channel, models, rules)
}

// [FORK] 直接写 channels.models、不走 Channel.Update() 的写路径（按 tag 批量改模型清单）
// 用这个入口。调用方必须在同一事务里、写完 models 之后调用：这里加锁重读渠道行，用库里的
// other_info 作基底，否则会覆盖并发写入的其它键。
func SuppressAddedListedModelsTx(tx *gorm.DB, channelId int, previousModels []string) error {
	return suppressAddedListedModels(tx, channelId, previousModels, nil, false)
}

// [FORK] 批量入口：按 tag 批量改模型清单时整批只读一次平台模型规则（否则 N 个渠道各扫
// 一遍 models 表，且此刻已持有 N 个渠道行锁，持锁时间随 N 线性增长）。规则由调用方在
// 同一事务内预载后传入，循环里每个渠道复用。
func SuppressAddedListedModelsBatchTx(tx *gorm.DB, rules []Model, channelId int, previousModels []string) error {
	return suppressAddedListedModels(tx, channelId, previousModels, rules, true)
}

func suppressAddedListedModels(tx *gorm.DB, channelId int, previousModels []string, rules []Model, rulesLoaded bool) error {
	var locked Channel
	err := lockForUpdate(tx).Select("id", "models", "model_mapping", "other_info").First(&locked, "id = ?", channelId).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return suppressListedModelsOnUpdate(tx, &locked, previousModels, rules, rulesLoaded)
}

// [FORK] 按 id 写 channels 的一部分列（上游模型同步 / 手动应用）用这个入口：行锁、写列、
// 按旧 models 落停供都在这里完成，调用方不自己持锁。差集必须用锁内读到的旧 models：先读
// 后写的窗口一旦被并发绑定插入，绑定进来的同名模型会被当成「本次新增」写进停供清单，接口
// 回 200 而选路不再派单。
//
// models 列仍是整体覆盖：调用方给的清单会盖掉读取之后才落库的并发绑定（与改动前一致），
// 只是那次绑定不会再被误停供。
func UpdateChannelColumnsTx(tx *gorm.DB, channelId int, columns map[string]any) error {
	var locked Channel
	if err := lockForUpdate(tx).Select("id", "models", "other_info").First(&locked, "id = ?", channelId).Error; err != nil {
		return err
	}
	if err := tx.Model(&Channel{}).Where("id = ?", channelId).Updates(columns).Error; err != nil {
		return err
	}
	// 写完之后再读一次：更新会跳过零值 / 缺省的列，只有库里的行才是这次写入生效的状态。
	var written Channel
	if err := tx.Select("id", "models", "model_mapping", "other_info").First(&written, "id = ?", channelId).Error; err != nil {
		return err
	}
	return SuppressListedModelsOnUpdate(tx, &written, locked.GetModels())
}

// [FORK] 编辑渠道时只处理相对旧清单新增的名字。
func SuppressListedModelsOnUpdate(tx *gorm.DB, channel *Channel, previousModels []string) error {
	return suppressListedModelsOnUpdate(tx, channel, previousModels, nil, false)
}

// rulesLoaded 为 true 时直接用调用方预载的 rules（含「空=表不存在」，不再查库）；
// 否则按需 loadModelRules。没有新增就两者都不做——平常保存渠道不该扫 models 表。
func suppressListedModelsOnUpdate(tx *gorm.DB, channel *Channel, previousModels []string, rules []Model, rulesLoaded bool) error {
	existing := make(map[string]struct{}, len(previousModels))
	for _, name := range previousModels {
		existing[strings.TrimSpace(name)] = struct{}{}
	}
	added := make([]string, 0, len(previousModels))
	for _, name := range channel.GetModels() {
		if _, ok := existing[strings.TrimSpace(name)]; !ok {
			added = append(added, name)
		}
	}
	if len(added) == 0 {
		return nil
	}
	if !rulesLoaded {
		var err error
		if rules, err = loadModelRules(tx); err != nil {
			return err
		}
	}
	return suppressListedModelsTx(tx, channel, added, rules)
}
