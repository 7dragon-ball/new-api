package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// [FORK] 渠道 base_url 改为「填到版本号为止」后，各 adaptor 只应补端点名。
// 这些用例锁住「新 URL == 升级前 URL」，避免某个类型少拼或多拼一段版本。
func TestVersionedChannelBaseURLBuildsTheSameUpstreamURL(t *testing.T) {
	cases := []struct {
		name        string
		channelType int
		format      types.RelayFormat
		mode        int
		baseURL     string
		path        string
		want        string
	}{
		{
			name:        "openai chat",
			channelType: constant.ChannelTypeOpenAI,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.openai.com/v1",
			path:        "/v1/chat/completions",
			want:        "https://api.openai.com/v1/chat/completions",
		},
		{
			name:        "openai cloudflare gateway",
			channelType: constant.ChannelTypeOpenAI,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://gateway.ai.cloudflare.com/v1/acct/gw/openai",
			path:        "/v1/chat/completions",
			want:        "https://gateway.ai.cloudflare.com/v1/acct/gw/openai/chat/completions",
		},
		{
			name:        "legacy host-only openai reseller",
			channelType: constant.ChannelTypeOpenAIMax,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://oa.api2d.net",
			path:        "/v1/chat/completions",
			want:        "https://oa.api2d.net/v1/chat/completions",
		},
		{
			name:        "openai claude conversion",
			channelType: constant.ChannelTypeOpenAI,
			format:      types.RelayFormatClaude,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://proxy.example/v1",
			want:        "https://proxy.example/v1/chat/completions",
		},
		{
			name:        "anthropic messages",
			channelType: constant.ChannelTypeAnthropic,
			format:      types.RelayFormatClaude,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.anthropic.com/v1",
			want:        "https://api.anthropic.com/v1/messages",
		},
		{
			name:        "anthropic cloudflare gateway",
			channelType: constant.ChannelTypeAnthropic,
			format:      types.RelayFormatClaude,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://gateway.ai.cloudflare.com/v1/acct/gw/anthropic/v1",
			want:        "https://gateway.ai.cloudflare.com/v1/acct/gw/anthropic/v1/messages",
		},
		{
			name:        "openrouter chat",
			channelType: constant.ChannelTypeOpenRouter,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://openrouter.ai/api/v1",
			path:        "/v1/chat/completions",
			want:        "https://openrouter.ai/api/v1/chat/completions",
		},
		{
			name:        "lingyiwanwu chat",
			channelType: constant.ChannelTypeLingYiWanWu,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.lingyiwanwu.com/v1",
			path:        "/v1/chat/completions",
			want:        "https://api.lingyiwanwu.com/v1/chat/completions",
		},
		{
			name:        "cohere chat",
			channelType: constant.ChannelTypeCohere,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.cohere.ai/v1",
			want:        "https://api.cohere.ai/v1/chat",
		},
		{
			name:        "cohere rerank",
			channelType: constant.ChannelTypeCohere,
			mode:        relayconstant.RelayModeRerank,
			baseURL:     "https://api.cohere.ai/v1",
			want:        "https://api.cohere.ai/v1/rerank",
		},
		{
			name:        "jina rerank",
			channelType: constant.ChannelTypeJina,
			mode:        relayconstant.RelayModeRerank,
			baseURL:     "https://api.jina.ai/v1",
			want:        "https://api.jina.ai/v1/rerank",
		},
		{
			name:        "jina embeddings",
			channelType: constant.ChannelTypeJina,
			mode:        relayconstant.RelayModeEmbeddings,
			baseURL:     "https://api.jina.ai/v1",
			want:        "https://api.jina.ai/v1/embeddings",
		},
		{
			name:        "siliconflow chat",
			channelType: constant.ChannelTypeSiliconFlow,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.siliconflow.cn/v1",
			path:        "/v1/chat/completions",
			want:        "https://api.siliconflow.cn/v1/chat/completions",
		},
		{
			name:        "siliconflow rerank",
			channelType: constant.ChannelTypeSiliconFlow,
			mode:        relayconstant.RelayModeRerank,
			baseURL:     "https://api.siliconflow.cn/v1",
			want:        "https://api.siliconflow.cn/v1/rerank",
		},
		{
			name:        "mistral chat",
			channelType: constant.ChannelTypeMistral,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.mistral.ai/v1",
			path:        "/v1/chat/completions",
			want:        "https://api.mistral.ai/v1/chat/completions",
		},
		{
			name:        "xai chat",
			channelType: constant.ChannelTypeXai,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.x.ai/v1",
			path:        "/v1/chat/completions",
			want:        "https://api.x.ai/v1/chat/completions",
		},
		{
			name:        "deepseek chat",
			channelType: constant.ChannelTypeDeepSeek,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.deepseek.com/v1",
			want:        "https://api.deepseek.com/v1/chat/completions",
		},
		{
			name:        "deepseek claude",
			channelType: constant.ChannelTypeDeepSeek,
			format:      types.RelayFormatClaude,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.deepseek.com/v1",
			want:        "https://api.deepseek.com/anthropic/v1/messages",
		},
		{
			name:        "deepseek fim",
			channelType: constant.ChannelTypeDeepSeek,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeCompletions,
			baseURL:     "https://api.deepseek.com/v1",
			want:        "https://api.deepseek.com/beta/completions",
		},
		{
			name:        "deepseek responses",
			channelType: constant.ChannelTypeDeepSeek,
			format:      types.RelayFormatOpenAIResponses,
			mode:        relayconstant.RelayModeResponses,
			baseURL:     "https://api.deepseek.com/v1",
			want:        "https://api.deepseek.com/responses",
		},
		{
			name:        "deepseek tools search",
			channelType: constant.ChannelTypeDeepSeek,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeToolsSearch,
			baseURL:     "https://api.deepseek.com/v1",
			want:        "https://api.deepseek.com/v1/tools/search",
		},
		{
			name:        "deepseek tools fetch",
			channelType: constant.ChannelTypeDeepSeek,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeToolsFetch,
			baseURL:     "https://api.deepseek.com/v1",
			want:        "https://api.deepseek.com/v1/tools/fetch",
		},
		{
			name:        "moonshot chat",
			channelType: constant.ChannelTypeMoonshot,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.moonshot.cn/v1",
			want:        "https://api.moonshot.cn/v1/chat/completions",
		},
		{
			name:        "moonshot claude",
			channelType: constant.ChannelTypeMoonshot,
			format:      types.RelayFormatClaude,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.moonshot.cn/v1",
			want:        "https://api.moonshot.cn/anthropic/v1/messages",
		},
		{
			name:        "zhipu chat",
			channelType: constant.ChannelTypeZhipu_v4,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://open.bigmodel.cn/api/paas/v4",
			want:        "https://open.bigmodel.cn/api/paas/v4/chat/completions",
		},
		{
			name:        "zhipu embeddings",
			channelType: constant.ChannelTypeZhipu_v4,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeEmbeddings,
			baseURL:     "https://open.bigmodel.cn/api/paas/v4",
			want:        "https://open.bigmodel.cn/api/paas/v4/embeddings",
		},
		{
			name:        "zhipu images",
			channelType: constant.ChannelTypeZhipu_v4,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeImagesGenerations,
			baseURL:     "https://open.bigmodel.cn/api/paas/v4",
			want:        "https://open.bigmodel.cn/api/paas/v4/images/generations",
		},
		{
			name:        "zhipu responses",
			channelType: constant.ChannelTypeZhipu_v4,
			format:      types.RelayFormatOpenAIResponses,
			mode:        relayconstant.RelayModeResponses,
			baseURL:     "https://open.bigmodel.cn/api/paas/v4",
			want:        "https://open.bigmodel.cn/api/v1/responses",
		},
		{
			name:        "zhipu claude",
			channelType: constant.ChannelTypeZhipu_v4,
			format:      types.RelayFormatClaude,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://open.bigmodel.cn/api/paas/v4",
			want:        "https://open.bigmodel.cn/api/anthropic/v1/messages",
		},
		{
			name:        "minimax chat",
			channelType: constant.ChannelTypeMiniMax,
			format:      types.RelayFormatOpenAI,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.minimax.chat/v1",
			want:        "https://api.minimax.chat/v1/text/chatcompletion_v2",
		},
		{
			name:        "minimax claude",
			channelType: constant.ChannelTypeMiniMax,
			format:      types.RelayFormatClaude,
			mode:        relayconstant.RelayModeChatCompletions,
			baseURL:     "https://api.minimax.chat/v1",
			want:        "https://api.minimax.chat/anthropic/v1/messages",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apiType, _ := common.ChannelType2APIType(tc.channelType)
			adaptor := GetAdaptor(apiType)
			require.NotNil(t, adaptor, "no adaptor for channel type %d", tc.channelType)
			info := &relaycommon.RelayInfo{
				RelayFormat:    tc.format,
				RelayMode:      tc.mode,
				RequestURLPath: tc.path,
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:    tc.channelType,
					ChannelBaseUrl: tc.baseURL,
				},
			}

			got, err := adaptor.GetRequestURL(info)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
