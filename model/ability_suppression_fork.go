package model

import (
	"encoding/json"
	"strings"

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
	encoded, err := json.Marshal(info)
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

// [FORK] 单个判定，供选路缓存与写入口复用。
//
// 两侧口径必须一致：写入一律存 strings.TrimSpace 后的名字，读侧也 trim 一次再比。
// channels.models 是逗号串，GetModels() 只 trim 两端、不 trim 每个元素（" a, b" 会
// 拆出 " b"），不在这里归一就会「写了停供但选路照旧供货」。
func isModelSuppressed(channel *Channel, modelName string) bool {
	return readSuppressedMap(channel.GetOtherInfo())[strings.TrimSpace(modelName)]
}
