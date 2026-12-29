package model

import (
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func IsChannelEnabledForGroupModel(group string, modelName string, channelID int) bool {
	if group == "" || modelName == "" || channelID <= 0 {
		return false
	}
	if !common.MemoryCacheEnabled {
		return isChannelEnabledForGroupModelDB(group, modelName, channelID)
	}

	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	if group2model2channels == nil {
		return false
	}

	if isChannelIDInList(group2model2channels[group][modelName], channelID) {
		return true
	}
	normalized := ratio_setting.RoutingMatchModelName(modelName)
	if normalized != "" && normalized != modelName {
		return isChannelIDInList(group2model2channels[group][normalized], channelID)
	}
	return false
}

func IsChannelEnabledForAnyGroupModel(groups []string, modelName string, channelID int) bool {
	if len(groups) == 0 {
		return false
	}
	for _, g := range groups {
		if IsChannelEnabledForGroupModel(g, modelName, channelID) {
			return true
		}
	}
	return false
}

func isChannelEnabledForGroupModelDB(group string, modelName string, channelID int) bool {
	candidates := []string{modelName}
	if normalized := ratio_setting.RoutingMatchModelName(modelName); normalized != "" && normalized != modelName {
		candidates = append(candidates, normalized)
	}
	suppressed := suppressedSetByChannelId(channelID)
	for _, name := range candidates {
		var count int64
		err := DB.Model(&Ability{}).
			Where(commonGroupCol+" = ? and model = ? and channel_id = ? and enabled = ?", group, name, channelID, true).
			Count(&count).Error
		if err != nil || count == 0 {
			continue
		}
		// [FORK] abilities 行在停供后依然存在（停供只写 other_info，不删关系），所以
		// 光看这一行会把「已停供」判成可用，让会话亲和 / WebSocket 锁定渠道绕过停供。
		// 缓存路径的候选列表在构建时已排除停供，这里必须按同一口径补一次判定。
		if isModelSuppressed(suppressed, name) {
			continue
		}
		return true
	}
	return false
}

func isChannelIDInList(list []int, channelID int) bool {
	return slices.Contains(list, channelID)
}
