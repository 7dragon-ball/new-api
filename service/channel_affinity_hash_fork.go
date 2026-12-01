package service

// [FORK] 渠道亲和的 gjson_hash 取值能力（对话前缀哈希）。
//
// 上游 channel_affinity.go 只有 gjson（把 JSON 路径的原文直接拼进 cache key）。
// 本 fork 增加 gjson_hash：取「首条 system + 首条 user」的稳定签名再哈希，得到与客户端无关的
// 会话标识——多数 agent 客户端并不发会话头，单靠请求头覆盖不到（调研见
// docs/superpowers/specs/2026-11-30-agent-session-id-survey.md）。这些函数从上游文件抽出，
// 全部为新增，改上游已有的部分只在 channel_affinity.go 以 // [FORK] 标记。

import (
	"encoding/json"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// affinityHashHexLen 取 SHA1 前 16 个 hex（64 bit）。保证 Redis key 长度恒定，
// 不像 gjson 那样把原文拼进 key。
const affinityHashHexLen = 16

// affinitySignatureMaxBytes 是参与签名的单个文本上限，防超长 prompt 拖慢哈希。
// 只用于哈希、不用于展示，所以按字节截断即可，无需 UTF-8 对齐。
const affinitySignatureMaxBytes = 4096

// readAffinityJSONValue 取 JSON 路径的「展示字符串」：标量去引号，对象/数组返回原始 JSON。
// gjson 与 gjson_hash 共用——差异只在「要不要哈希」，取值口径必须同一份。
func readAffinityJSONValue(c *gin.Context, path string) (string, bool) {
	if c == nil || path == "" {
		return "", false
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return "", false
	}
	values, err := common.ReadBodyJSONFields(storage, path)
	if err != nil || len(values) == 0 {
		return "", false
	}
	res := values[0]
	if !res.Exists() {
		return "", false
	}
	switch res.Type {
	case ojson.String, ojson.Number, ojson.True, ojson.False:
		return strings.TrimSpace(res.String()), true
	default:
		return strings.TrimSpace(res.Raw), true
	}
}

// deriveAffinityKey 从请求体派生与客户端无关的会话键：
// SHA1(首条 system 签名 + "\x00" + 首条 user 签名)，取前 16 hex。
//
// 为什么取「首条 system + 首条 user」而不是全部消息：
//   - 多轮对话里历史消息每轮追加，全量哈希会每轮变化 → 粘性完全失效；
//   - system 与首条 user 在一次对话中恒定，且两者一起才能区分「同一 agent 的不同对话」
//     （只取 system 会让同一 agent 的所有对话撞到同一个键）。
//
// 不取 user / metadata.user_id 作键：那是用户级粒度，会把该用户的并行对话钉到同一条渠道
// （与 token_id 兜底同一个错误）。
func deriveAffinityKey(c *gin.Context) string {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return ""
	}
	// 只取 messages 一个顶层字段，避免把整个长 body 解成 map（多 MB 的多模态请求会放大内存）。
	values, err := common.ReadBodyJSONFields(storage, "messages")
	if err != nil || len(values) == 0 || !values[0].Exists() || !values[0].IsArray() {
		return ""
	}
	var msgs []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal([]byte(values[0].Raw), &msgs); err != nil {
		return ""
	}
	var system, firstUser string
	for _, m := range msgs {
		switch m.Role {
		case "system", "developer":
			if system == "" {
				system = contentSignature(m.Content)
			}
		case "user":
			if firstUser == "" {
				firstUser = contentSignature(m.Content)
			}
		}
		if system != "" && firstUser != "" {
			break
		}
	}
	if system == "" && firstUser == "" {
		return ""
	}
	digest := common.Sha1([]byte(system + "\x00" + firstUser))
	return digest[:affinityHashHexLen]
}

// contentSignature 取单条消息 content 的会话级稳定签名。
//
// 多模态 part 只入 "[type]" 占位、不进内容摘要：同一张图的 URL 逐轮可能变化
// （签名 URL / 重新编码的 base64），内容入键会让键随轮漂移、粘性名存实亡。
// 占位仍能区分「有无图片 / 图片数量」。
func contentSignature(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if s[0] == '"' {
		var str string
		if json.Unmarshal(raw, &str) != nil {
			return ""
		}
		return truncateSignature(str)
	}
	if s[0] != '[' {
		return ""
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "" || p.Type == "text" {
			b.WriteString(p.Text)
			continue
		}
		b.WriteString("\n[" + p.Type + "]\n")
	}
	return truncateSignature(strings.TrimSpace(b.String()))
}

// truncateSignature 按字节截断到 affinitySignatureMaxBytes。
func truncateSignature(s string) string {
	if len(s) > affinitySignatureMaxBytes {
		return s[:affinitySignatureMaxBytes]
	}
	return s
}
