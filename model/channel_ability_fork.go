package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// [FORK] 模型上架页「添加 / 删除供应关系」的错误。与优先级写接口同一种写法：
// 用 common.NewMessage 让 message 同时是前端 locale 文件里的 key（message_key）。
var (
	ErrAbilityChannelNotFound = common.NewMessage("Channel does not exist")
	ErrAbilityGroupNotFound   = common.NewMessage("The channel does not provide this group")
	ErrAbilityMappingInvalid  = common.NewMessage("The channel model mapping is not valid JSON")
)

// [FORK] AddAbility 返回的绑定结果：库里实际生效的值。幂等分支不覆盖已有的 priority，
// upstream_model 传空时也不动 model_mapping，所以接口回显不能直接照抄请求值。
type AbilityBinding struct {
	Priority      int64
	UpstreamModel string
}

// [FORK] AddAbility 在模型上架页新增一条供应关系（平台模型 × 渠道）。
//
// abilities 是 channels 的派生产物，只插一行会在两处失效：InitChannelCache 的候选
// 列表直接遍历 channels.models（不读 abilities），选路根本看不到这一行；任何一次
// UpdateAbilities（改渠道、批量打标签、删模型元数据、上游模型同步）都会先删光该渠道
// 的 abilities 行再按 channels.models 重建，这一行随即消失。所以这里以渠道的
// models 列为权威：把模型名写进去（给了 upstream_model 时同时写 model_mapping），
// 再按渠道当前状态重建 abilities，最后把目标行的 priority 改成调用方要求的值。
func AddAbility(modelName string, channelId int, group string, upstreamModel string, priority int64) (AbilityBinding, error) {
	var binding AbilityBinding
	if priority < minAbilityPriority || priority > maxAbilityPriority {
		return binding, ErrAbilityPriorityRange
	}
	upstreamModel = strings.TrimSpace(upstreamModel)
	err := DB.Transaction(func(tx *gorm.DB) error {
		channel, err := lockAbilityChannel(tx, channelId)
		if err != nil {
			return err
		}
		rawGroup, resolvedModel, ok := resolveAbilityRelation(channel, group, modelName)
		if !ok {
			return ErrAbilityGroupNotFound
		}
		// [FORK] 关系已存在时幂等成功，而不是 400：
		//  1. 前端靠 200 走完 applyWriteDone + reset，否则那条「新增行」永远清不掉；
		//  2. 顺手清掉停供标记，让「重新绑定」真的恢复供给；
		//  3. 一般不写 priority —— 请求里的值来自界面默认 1，写下去会覆盖库里的真实优先级、
		//     改变派单顺序。例外一：库里的优先级从未设置过（0 / NULL，渠道默认值），那是
		//     「没设置」而不是一个档位，按请求值落库才能让绑定后显示界面 1 而不是被读侧
		//     归一成 999（最不优先）；例外二：abilities 行缺失、本次刚补建出来的那行，见下。
		if channelHasAbilityModel(channel, resolvedModel) {
			// 显式给了上游名就照调用方的选择写：不同 = 改别名目标（新建态重绑时新建面板的
			// savedRows 恒为空，供应表无从绕开「先删后增」）；相同 = 直连同名，由
			// applyAbilityChannelModel 删掉旧别名键。静默保留旧映射会让用户选了 A 刷新
			// 后仍是 B，接口还回 200。空值才表示「不动映射」，那可能正是管理员在渠道接入
			// 里配好的路由。
			if upstreamModel != "" {
				if err := applyAbilityChannelModel(tx, channel, resolvedModel, upstreamModel, true); err != nil {
					return err
				}
			}
			if err := RestoreModelTx(tx, channel, resolvedModel); err != nil {
				return err
			}
			var stored Ability
			err := abilityRowQuery(tx, rawGroup, resolvedModel, channelId).First(&stored).Error
			// 这一行是本次 UpdateAbilities 刚重建出来的：它拿的是 channels.priority，
			// 不是历史上设置过的单条优先级，所以不能当成「已有优先级」保留。
			rebuilt := errors.Is(err, gorm.ErrRecordNotFound)
			if rebuilt {
				// channels.models 有这个名字、abilities 行却不在（重建中间态，例如 Insert 的
				// AddAbilities 失败）。缓存关闭时选路只读 abilities，直接回 200 会让接口说成功
				// 而请求永远选不到这个渠道，所以补齐整列再按同一优先级规则收尾。
				if err := channel.UpdateAbilities(tx); err != nil {
					return err
				}
				stored = Ability{}
				err = abilityRowQuery(tx, rawGroup, resolvedModel, channelId).First(&stored).Error
			}
			if err != nil {
				return err
			}
			if !rebuilt && stored.Priority != nil && *stored.Priority > 0 {
				binding.Priority = *stored.Priority
			} else {
				if err := abilityRowQuery(tx, rawGroup, resolvedModel, channelId).Update("priority", priority).Error; err != nil {
					return err
				}
				binding.Priority = priority
			}
			binding.UpstreamModel = abilityUpstreamModel(channel, resolvedModel)
			return nil
		}
		if err := applyAbilityChannelModel(tx, channel, resolvedModel, upstreamModel, true); err != nil {
			return err
		}
		// 停供清单在模型被移出 channels.models 时不会自动清理，新建关系必须在这里
		// 清一次，否则「曾停供 → 渠道接入移除模型 → 上架页重新绑定」会回 200 但选路
		// 永远过滤掉这个渠道。
		if err := RestoreModelTx(tx, channel, resolvedModel); err != nil {
			return err
		}
		if err := channel.UpdateAbilities(tx); err != nil {
			return err
		}
		// UpdateAbilities 给新行的 priority 是 channel.Priority，这里改成调用方要求的值
		// （缺省 1）。先确认重建后确实有这一行，避免把「模型列没写进去」当成成功。
		var count int64
		if err := abilityRowQuery(tx, rawGroup, resolvedModel, channelId).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return ErrAbilityPriorityNotFound
		}
		if err := abilityRowQuery(tx, rawGroup, resolvedModel, channelId).Update("priority", priority).Error; err != nil {
			return err
		}
		binding.Priority = priority
		binding.UpstreamModel = abilityUpstreamModel(channel, resolvedModel)
		return nil
	})
	if err != nil {
		return binding, err
	}
	BumpSyncTopic(SyncTopicChannels)
	return binding, nil
}

// [FORK] DeleteAbility 删除一条供应关系：别名从 channels.models 摘掉模型名（同时清掉
// model_mapping 里对应的键）并重建 abilities；原生同名只写停供清单，models 不动。
//
// 已知边界：channels.models 是渠道级而不是 group 级的列，多 group 渠道删一条会
// 连带移除其它 group 下的同名行——这与「在渠道接入改模型清单」的行为一致。
func DeleteAbility(modelName string, channelId int, group string) error {
	err := DB.Transaction(func(tx *gorm.DB) error {
		channel, err := lockAbilityChannel(tx, channelId)
		if err != nil {
			return err
		}
		_, resolvedModel, ok := resolveAbilityRelation(channel, group, modelName)
		if !ok {
			return ErrAbilityGroupNotFound
		}
		// 存在性同样看 channels.models：abilities 行可能正处在「已删、models 未改」
		// 的重建中间态，用它判断会让一条仍在选路的关系删不掉，前端拿到 404 但渠道
		// 仍被选路。模型不在 models 里就说明这条关系本来就不存在。
		if !channelHasAbilityModel(channel, resolvedModel) {
			return ErrAbilityPriorityNotFound
		}
		// [FORK] 别名与原生同名分开处理。判据与 applyAbilityChannelModel 的写规则对称：
		// model_mapping 有该键且目标 ≠ 键 = 本产品上架时写的别名，可以摘；
		// 没有键 = 渠道自己的上游模型，只能停供，不能从 models 删（那会连「重新绑定」的依据一起没了）。
		if aliasKeyOf(channel, resolvedModel) {
			if err := applyAbilityChannelModel(tx, channel, resolvedModel, "", false); err != nil {
				return err
			}
			return channel.UpdateAbilities(tx)
		}
		return SuppressModelTx(tx, channel, resolvedModel)
	})
	if err != nil {
		return err
	}
	BumpSyncTopic(SyncTopicChannels)
	return nil
}

// [FORK] 这条关系实际路由到的上游模型名：model_mapping 有键就是别名目标，没有键就是
// 直连同名。接口回显要的是它，不是请求里可以缺省的 upstream_model。
func abilityUpstreamModel(channel *Channel, modelName string) string {
	raw := strings.TrimSpace(channel.GetModelMapping())
	if raw != "" && raw != "{}" && raw != "null" {
		mapping := map[string]string{}
		if err := common.UnmarshalJsonStr(raw, &mapping); err == nil {
			if target := strings.TrimSpace(mapping[modelName]); target != "" {
				return target
			}
		}
	}
	return modelName
}

// [FORK] 查一条供应关系的 abilities 行；group 必须传渠道 group 列里的原始 token。
func abilityRowQuery(tx *gorm.DB, group, modelName string, channelId int) *gorm.DB {
	return tx.Model(&Ability{}).Where(commonGroupCol+" = ? AND model = ? AND channel_id = ?", group, modelName, channelId)
}

// [FORK] 锁住渠道行并读回。供应关系的两条写路径都要先锁：读 models 列再写回是
// 读改写，不加锁时两个并发新增会丢一条。
func lockAbilityChannel(tx *gorm.DB, channelId int) (*Channel, error) {
	var channel Channel
	err := lockForUpdate(tx).First(&channel, "id = ?", channelId).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrAbilityChannelNotFound
	}
	if err != nil {
		return nil, err
	}
	return &channel, nil
}

// [FORK] 三个写接口（新增 / 删除 / 改优先级）共用的关系定位：统一 group 缺省值、
// 渠道原始 group token 与 model 的空白归一化。
//
// abilities.group 写的是 channels.group 的原始 token（UpdateAbilities 不 trim），
// abilities.model 写的是 trim 过的模型名，所以三个入口必须用同一套口径，否则同一个
// 逻辑关系在不同接口里有的能查到、有的查不到（例如 channels.group = "default, vip"
// 时原始 token 是 " vip"）。
func resolveAbilityRelation(channel *Channel, group, modelName string) (rawGroup string, resolvedModel string, ok bool) {
	if group == "" {
		group = "default"
	}
	rawGroup, ok = resolveAbilityGroup(channel, group)
	return rawGroup, strings.TrimSpace(modelName), ok
}

// [FORK] 渠道是否供应某个模型。判据只看 channels.models：缓存选路的候选列表由这一列
// 派生，abilities 只是它的重建产物，可能在重建过程中短暂缺失。用 abilities 行判存在性
// 会让 DELETE 删不掉一条仍在选路的关系，也会让新增被一条孤儿行挡住。
func channelHasAbilityModel(channel *Channel, modelName string) bool {
	for _, name := range channel.GetModels() {
		if strings.TrimSpace(name) == modelName {
			return true
		}
	}
	return false
}

// [FORK] 在渠道的 group 列表里找到与调用方给定 group 对得上的原始 token。
// UpdateAbilities 重建 abilities 时按 channels.group 的原始 token 写 group 列
// （不做 trim），所以这里也必须返回原始 token，否则刚重建出来的行查不到。
func resolveAbilityGroup(channel *Channel, group string) (string, bool) {
	for _, token := range strings.Split(channel.Group, ",") {
		if strings.TrimSpace(token) == group {
			return token, true
		}
	}
	return "", false
}

// [FORK] 把模型名加进 / 移出渠道的 models 列，并同步 model_mapping。
//
// 只改这一个模型名，其它模型与其它映射键原样保留。mapping 解析失败时直接报错，
// 不静默丢掉已有的映射——那条丢失没有任何地方会提示。
func applyAbilityChannelModel(tx *gorm.DB, channel *Channel, modelName, upstreamModel string, add bool) error {
	mapping := map[string]string{}
	raw := strings.TrimSpace(channel.GetModelMapping())
	if raw != "" && raw != "{}" {
		if err := common.UnmarshalJsonStr(raw, &mapping); err != nil {
			return ErrAbilityMappingInvalid
		}
	}
	// JSON 字面量 null 也解析成功（"null" → nil map），后面写映射会 panic。
	if mapping == nil {
		mapping = map[string]string{}
	}

	models := channel.GetModels()
	mappingChanged := false
	if add {
		present := false
		kept := make([]string, 0, len(models)+1)
		for _, name := range models {
			if name == "" {
				continue
			}
			kept = append(kept, name)
			if strings.TrimSpace(name) == modelName {
				present = true
			}
		}
		if !present {
			kept = append(kept, modelName)
		}
		models = kept
		// 只有调用方明确给了上游模型名才动映射：空值表示「直连同名」，
		// 此时不能删掉渠道接入里已配好的映射（那是管理员改过的路由）。
		if upstreamModel != "" {
			if upstreamModel == modelName {
				if _, ok := mapping[modelName]; ok {
					delete(mapping, modelName)
					mappingChanged = true
				}
			} else {
				mapping[modelName] = upstreamModel
				mappingChanged = true
			}
		}
	} else {
		kept := make([]string, 0, len(models))
		for _, name := range models {
			if name != "" && strings.TrimSpace(name) != modelName {
				kept = append(kept, name)
			}
		}
		models = kept
		if _, ok := mapping[modelName]; ok {
			delete(mapping, modelName)
			mappingChanged = true
		}
	}

	channel.Models = strings.Join(models, ",")
	updates := map[string]any{"models": channel.Models}
	if mappingChanged {
		if len(mapping) == 0 {
			channel.ModelMapping = common.GetPointer("")
		} else {
			encoded, err := common.Marshal(mapping)
			if err != nil {
				return err
			}
			channel.ModelMapping = common.GetPointer(string(encoded))
		}
		updates["model_mapping"] = *channel.ModelMapping
	}
	return tx.Model(&Channel{}).Where("id = ?", channel.Id).Updates(updates).Error
}

// [FORK] channels.models 里的这个名字是不是「本产品上架时写的别名」。
// 与 applyAbilityChannelModel 的写规则对称：它只在 upstreamModel != modelName 时写键。
func aliasKeyOf(channel *Channel, modelName string) bool {
	_, ok := aliasModelNamesOf(channel)[strings.TrimSpace(modelName)]
	return ok
}

// [FORK] 全部别名键（键=模型名，目标非空且目标≠键）。停供判定要一次查一批名字，
// 逐个调 aliasKeyOf 会把 model_mapping 解析成百上千遍。
func aliasModelNamesOf(channel *Channel) map[string]struct{} {
	out := make(map[string]struct{})
	raw := strings.TrimSpace(channel.GetModelMapping())
	if raw == "" || raw == "{}" || raw == "null" {
		return out
	}
	mapping := map[string]string{}
	if err := common.UnmarshalJsonStr(raw, &mapping); err != nil {
		return out
	}
	for name, target := range mapping {
		trimmedName := strings.TrimSpace(name)
		if trimmedName == "" {
			continue
		}
		if target = strings.TrimSpace(target); target != "" && target != trimmedName {
			out[trimmedName] = struct{}{}
		}
	}
	return out
}
