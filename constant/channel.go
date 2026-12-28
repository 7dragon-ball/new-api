package constant

import (
	"regexp"
	"strings"
)

const (
	ChannelTypeUnknown        = 0
	ChannelTypeOpenAI         = 1
	ChannelTypeMidjourney     = 2
	ChannelTypeAzure          = 3
	ChannelTypeOllama         = 4
	ChannelTypeMidjourneyPlus = 5
	ChannelTypeOpenAIMax      = 6
	ChannelTypeOhMyGPT        = 7
	ChannelTypeCustom         = 8
	ChannelTypeAILS           = 9
	ChannelTypeAIProxy        = 10
	ChannelTypePaLM           = 11
	ChannelTypeAPI2GPT        = 12
	ChannelTypeAIGC2D         = 13
	ChannelTypeAnthropic      = 14
	ChannelTypeBaidu          = 15
	ChannelTypeZhipu          = 16
	ChannelTypeAli            = 17
	ChannelTypeXunfei         = 18
	ChannelType360            = 19
	ChannelTypeOpenRouter     = 20
	ChannelTypeAIProxyLibrary = 21
	ChannelTypeFastGPT        = 22
	ChannelTypeTencent        = 23
	ChannelTypeGemini         = 24
	ChannelTypeMoonshot       = 25
	ChannelTypeZhipu_v4       = 26
	ChannelTypePerplexity     = 27
	ChannelTypeLingYiWanWu    = 31
	ChannelTypeAws            = 33
	ChannelTypeCohere         = 34
	ChannelTypeMiniMax        = 35
	ChannelTypeSunoAPI        = 36
	ChannelTypeDify           = 37
	ChannelTypeJina           = 38
	ChannelCloudflare         = 39
	ChannelTypeSiliconFlow    = 40
	ChannelTypeVertexAi       = 41
	ChannelTypeMistral        = 42
	ChannelTypeDeepSeek       = 43
	ChannelTypeMokaAI         = 44
	ChannelTypeVolcEngine     = 45
	ChannelTypeBaiduV2        = 46
	ChannelTypeXinference     = 47
	ChannelTypeXai            = 48
	ChannelTypeCoze           = 49
	ChannelTypeKling          = 50
	ChannelTypeJimeng         = 51
	ChannelTypeVidu           = 52
	ChannelTypeSubmodel       = 53
	ChannelTypeDoubaoVideo    = 54
	ChannelTypeSora           = 55
	ChannelTypeReplicate      = 56
	ChannelTypeCodex          = 57
	ChannelTypeAdvancedCustom = 58
	ChannelTypeSub2API        = 59
	ChannelTypeNewAPI         = 60
	ChannelTypeTaskPlugin     = 61
	ChannelTypeVLLM           = 62
	ChannelTypeSGLang         = 63
	ChannelTypeDummy          // this one is only for count, do not add any channel after this

)

// [FORK] 渠道 base_url 改为「填到版本号为止」：默认地址带版本段，adaptor 只补端点名。
// 上游默认是 host-only、由 relay 固定拼版本；改法见 fork/README.md「二十四」。
// ChannelBaseURLs 保存各渠道类型的内置默认 Base URL。
// 非空值会通过 /api/channel/default_base_urls 下发到前端，作为渠道表单的 API 地址占位提示。
//
// Types listed in VersionedBaseURLPrefixes store the API version in base_url
// (e.g. https://api.openai.com/v1); their adaptors append endpoint names only.
var ChannelBaseURLs = []string{
	"",                                    // 0
	"https://api.openai.com/v1",           // 1
	"https://oa.api2d.net",                // 2
	"",                                    // 3
	"http://localhost:11434",              // 4
	"https://api.openai-sb.com",           // 5
	"https://api.openaimax.com",           // 6
	"https://api.ohmygpt.com",             // 7
	"",                                    // 8
	"https://api.caipacity.com",           // 9
	"https://api.aiproxy.io",              // 10
	"",                                    // 11
	"https://api.api2gpt.com",             // 12
	"https://api.aigc2d.com",              // 13
	"https://api.anthropic.com/v1",        // 14
	"https://aip.baidubce.com",            // 15
	"https://open.bigmodel.cn",            // 16
	"https://dashscope.aliyuncs.com",      // 17
	"",                                    // 18
	"https://api.360.cn",                  // 19
	"https://openrouter.ai/api/v1",        // 20
	"https://api.aiproxy.io",              // 21
	"https://fastgpt.run/api/openapi",     // 22
	"https://hunyuan.tencentcloudapi.com", //23
	"https://generativelanguage.googleapis.com", //24
	"https://api.moonshot.cn/v1",                //25
	"https://open.bigmodel.cn/api/paas/v4",      //26
	"https://api.perplexity.ai",                 //27
	"",                                          //28
	"",                                          //29
	"",                                          //30
	"https://api.lingyiwanwu.com/v1",            //31
	"",                                          //32
	"",                                          //33
	"https://api.cohere.ai/v1",                  //34
	"https://api.minimax.chat/v1",               //35
	"",                                          //36
	"https://api.dify.ai",                       //37
	"https://api.jina.ai/v1",                    //38
	"https://api.cloudflare.com",                //39
	"https://api.siliconflow.cn/v1",             //40
	"",                                          //41
	"https://api.mistral.ai/v1",                 //42
	"https://api.deepseek.com/v1",               //43
	"https://api.moka.ai",                       //44
	"https://ark.cn-beijing.volces.com",         //45
	"https://qianfan.baidubce.com",              //46
	"",                                          //47
	"https://api.x.ai/v1",                       //48
	"https://api.coze.cn",                       //49
	"https://api.klingai.com",                   //50
	"https://visual.volcengineapi.com",          //51
	"https://api.vidu.cn",                       //52
	"https://llm.submodel.ai",                   //53
	"https://ark.cn-beijing.volces.com",         //54
	"https://api.openai.com",                    //55
	"https://api.replicate.com",                 //56
	"https://chatgpt.com",                       //57
	"",                                          //58
	"",                                          //59
	"",                                          //60
	"",                                          //61
	"",                                          //62
	"",                                          //63
}

func GetChannelBaseURL(channelType int) string {
	if channelType < 0 || channelType >= len(ChannelBaseURLs) {
		return ""
	}
	return ChannelBaseURLs[channelType]
}

// [FORK] 哪些渠道类型的 base_url 带版本段，是本次定制的唯一判定表。
// VersionedBaseURLPrefixes lists the channel types whose base_url stores the
// upstream API version prefix (for example https://api.openai.com/v1 or
// https://open.bigmodel.cn/api/paas/v4).
//
// For these types the adaptors append endpoint names only (/chat/completions,
// /models, /messages), never the version, so an operator can point a channel at
// any compatible proxy and keep the version that proxy actually serves.
// Types outside this table keep their legacy host-only base_url and the
// adaptors keep appending the version themselves (Ali, Volcengine, Gemini,
// Baidu, Tencent, Xunfei, Cloudflare and the task/video protocols, whose
// version segment is not a stable prefix of the request path).
var VersionedBaseURLPrefixes = map[int]string{
	ChannelTypeOpenAI:      "/v1",
	ChannelTypeAnthropic:   "/v1",
	ChannelTypeOpenRouter:  "/api/v1",
	ChannelTypeMoonshot:    "/v1",
	ChannelTypeZhipu_v4:    "/api/paas/v4",
	ChannelTypeLingYiWanWu: "/v1",
	ChannelTypeCohere:      "/v1",
	ChannelTypeMiniMax:     "/v1",
	ChannelTypeJina:        "/v1",
	ChannelTypeSiliconFlow: "/v1",
	ChannelTypeMistral:     "/v1",
	ChannelTypeDeepSeek:    "/v1",
	ChannelTypeXai:         "/v1",
}

// TODO(base-url): deepseek/moonshot/zhipu_4v/minimax 已改用 relaycommon.RootBaseURL；
// openai/mistral/xai/siliconflow 仍各自 TrimPrefix("/v1")。加下一个版本化类型前
// 把「裁请求路径版本段」也抽到 relay/common，避免这 4 处漏改。

// ChannelBaseURLVersion returns the version prefix a versioned channel type
// keeps in base_url. ok is false for channel types that still use a host-only
// base_url.
func ChannelBaseURLVersion(channelType int) (prefix string, ok bool) {
	prefix, ok = VersionedBaseURLPrefixes[channelType]
	return prefix, ok
}

// [FORK] 版本化渠道的 base_url 可以指向自有兼容代理，版本根不一定是内置那一段
// （OpenRouter 常是 /v1，智谱兼容代理可能是 /v4），所以按「末尾是不是版本段」
// 判断，而不是只认某个固定前缀。同一口径供保存校验、主机根回退和倍率同步复用。
var channelBaseURLVersionSuffixPattern = regexp.MustCompile(`(?i)/(?:api/)?(?:paas/)?v[0-9]+[a-z0-9]*(?:[.-][a-z0-9]+)*$`)

// ChannelBaseURLVersionSuffix returns the trailing API version segment of a
// base_url (for example /v1, /api/v1, /api/paas/v4). ok is false when the URL
// does not end with a version segment.
func ChannelBaseURLVersionSuffix(baseURL string) (suffix string, ok bool) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return "", false
	}
	loc := channelBaseURLVersionSuffixPattern.FindStringIndex(trimmed)
	if loc == nil {
		return "", false
	}
	return trimmed[loc[0]:], true
}

var ChannelTypeNames = map[int]string{
	ChannelTypeUnknown:        "Unknown",
	ChannelTypeOpenAI:         "OpenAI",
	ChannelTypeMidjourney:     "Midjourney",
	ChannelTypeAzure:          "Azure",
	ChannelTypeOllama:         "Ollama",
	ChannelTypeMidjourneyPlus: "MidjourneyPlus",
	ChannelTypeOpenAIMax:      "OpenAIMax",
	ChannelTypeOhMyGPT:        "OhMyGPT",
	ChannelTypeCustom:         "Custom",
	ChannelTypeAILS:           "AILS",
	ChannelTypeAIProxy:        "AIProxy",
	ChannelTypePaLM:           "PaLM",
	ChannelTypeAPI2GPT:        "API2GPT",
	ChannelTypeAIGC2D:         "AIGC2D",
	ChannelTypeAnthropic:      "Anthropic",
	ChannelTypeBaidu:          "Baidu",
	ChannelTypeZhipu:          "Zhipu",
	ChannelTypeAli:            "Ali",
	ChannelTypeXunfei:         "Xunfei",
	ChannelType360:            "360",
	ChannelTypeOpenRouter:     "OpenRouter",
	ChannelTypeAIProxyLibrary: "AIProxyLibrary",
	ChannelTypeFastGPT:        "FastGPT",
	ChannelTypeTencent:        "Tencent",
	ChannelTypeGemini:         "Gemini",
	ChannelTypeMoonshot:       "Moonshot",
	ChannelTypeZhipu_v4:       "ZhipuV4",
	ChannelTypePerplexity:     "Perplexity",
	ChannelTypeLingYiWanWu:    "LingYiWanWu",
	ChannelTypeAws:            "AWS",
	ChannelTypeCohere:         "Cohere",
	ChannelTypeMiniMax:        "MiniMax",
	ChannelTypeSunoAPI:        "SunoAPI",
	ChannelTypeDify:           "Dify",
	ChannelTypeJina:           "Jina",
	ChannelCloudflare:         "Cloudflare",
	ChannelTypeSiliconFlow:    "SiliconFlow",
	ChannelTypeVertexAi:       "VertexAI",
	ChannelTypeMistral:        "Mistral",
	ChannelTypeDeepSeek:       "DeepSeek",
	ChannelTypeMokaAI:         "MokaAI",
	ChannelTypeVolcEngine:     "VolcEngine",
	ChannelTypeBaiduV2:        "BaiduV2",
	ChannelTypeXinference:     "Xinference",
	ChannelTypeXai:            "xAI",
	ChannelTypeCoze:           "Coze",
	ChannelTypeKling:          "Kling",
	ChannelTypeJimeng:         "Jimeng",
	ChannelTypeVidu:           "Vidu",
	ChannelTypeSubmodel:       "Submodel",
	ChannelTypeDoubaoVideo:    "Doubao",
	ChannelTypeSora:           "Sora",
	ChannelTypeReplicate:      "Replicate",
	ChannelTypeCodex:          "ChatGPT Subscription (Codex)",
	ChannelTypeAdvancedCustom: "Advanced Custom",
	ChannelTypeSub2API:        "Sub2API",
	ChannelTypeNewAPI:         "New API",
	ChannelTypeTaskPlugin:     "Task Plugin",
	ChannelTypeVLLM:           "vLLM",
	ChannelTypeSGLang:         "SGLang",
}

func GetChannelTypeName(channelType int) string {
	if name, ok := ChannelTypeNames[channelType]; ok {
		return name
	}
	return "Unknown"
}

type ChannelSpecialBase struct {
	ClaudeBaseURL string
	OpenAIBaseURL string
}

var ChannelSpecialBases = map[string]ChannelSpecialBase{
	"glm-coding-plan": {
		ClaudeBaseURL: "https://open.bigmodel.cn/api/anthropic",
		OpenAIBaseURL: "https://open.bigmodel.cn/api/coding/paas/v4",
	},
	"glm-coding-plan-international": {
		ClaudeBaseURL: "https://api.z.ai/api/anthropic",
		OpenAIBaseURL: "https://api.z.ai/api/coding/paas/v4",
	},
	"kimi-coding-plan": {
		ClaudeBaseURL: "https://api.kimi.com/coding",
		OpenAIBaseURL: "https://api.kimi.com/coding/v1",
	},
	"doubao-coding-plan": {
		ClaudeBaseURL: "https://ark.cn-beijing.volces.com/api/coding",
		OpenAIBaseURL: "https://ark.cn-beijing.volces.com/api/coding/v3",
	},
}

// IsAdvancedCustomChannel includes named channels backed by route presets.
func IsAdvancedCustomChannel(channelType int) bool {
	switch channelType {
	case ChannelTypeAdvancedCustom, ChannelTypeVLLM, ChannelTypeSGLang:
		return true
	default:
		return false
	}
}
