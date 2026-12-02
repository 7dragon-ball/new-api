package service

// [FORK] 渠道亲和的 gjson_hash 取值能力（对话前缀哈希）。
//
// 上游 channel_affinity.go 只有 gjson（把 JSON 路径的原文直接拼进 cache key）。
// 本 fork 增加 gjson_hash：取「首条 system + 首条 user」的稳定签名再哈希，得到与客户端无关的
// 会话标识——多数 agent 客户端并不发会话头，单靠请求头覆盖不到（调研见
// docs/superpowers/specs/2026-11-30-agent-session-id-survey.md）。这些函数从上游文件抽出，
// 全部为新增，改上游已有的部分只在 channel_affinity.go 以 // [FORK] 标记。

import (
	"strconv"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

const (
	// affinityHashHexLen 取 SHA1 前 16 个 hex（64 bit）。保证 Redis key 长度恒定，
	// 不像 gjson 那样把原文拼进 key。
	affinityHashHexLen = 16

	// affinitySignatureMaxBytes 是参与签名的单个文本上限，防超长 prompt 拖慢哈希。
	// 只用于哈希、不用于展示，所以按字节截断即可，无需 UTF-8 对齐。
	affinitySignatureMaxBytes = 4096

	// affinitySignatureMaxProbe 限定「签名仍为空时继续往后找」的次数。每次探测都要扫一遍 body，
	// 消息多且前面全是空 content（工具调用场景常见）时不做上限会退化成 O(N²)。
	// 超过上限就放弃派生（退回无亲和），而不是继续扫。
	affinitySignatureMaxProbe = 64

	// affinityDefaultMessagesPath 是 gjson_hash 默认取值的消息数组路径。
	// 规则可用 key_sources[].path 指向别的数组（Responses 的 input 同样是 [{role, content}]）。
	affinityDefaultMessagesPath = "messages"
)

// readAffinityJSONValue 取 `gjson` 路径的「展示字符串」：标量去引号，对象/数组返回原始 JSON。
// 与 `gjson_hash` 放同一文件，便于对照两种取值的口径（一个进 key 原文、一个进哈希）。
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
//
// 内存：先只投影 role 列（`<path>.#.role`，结果仅含 role 字符串），命中的消息再按索引单独取
// content。长历史（尤其多模态 base64）不进内存，也不再需要把整个 messages 数组解成结构体。
func deriveAffinityKey(c *gin.Context, path string) string {
	if c == nil {
		return ""
	}
	if path == "" {
		path = affinityDefaultMessagesPath
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return ""
	}
	roles, err := common.ReadBodyJSONFields(storage, path+".#.role")
	if err != nil || len(roles) == 0 || !roles[0].Exists() || !roles[0].IsArray() {
		return ""
	}
	var roleList []string
	if err := common.UnmarshalJsonStr(roles[0].Raw, &roleList); err != nil {
		return ""
	}
	// 投影会跳过缺 role 的元素（结果数组变短），按投影索引去取 content 就取错消息了。
	// 正常请求每条都带 role；一旦长度对不上（畸形元素），退回整段解码，语义与旧实现一致。
	counts, err := common.ReadBodyJSONFields(storage, path+".#")
	if err != nil || len(counts) == 0 || !counts[0].Exists() {
		return ""
	}
	var messagesLen int
	if common.UnmarshalJsonStr(counts[0].Raw, &messagesLen) != nil || messagesLen != len(roleList) {
		return deriveAffinityKeyByDecoding(storage, path)
	}
	var system, firstUser string
	probes := 0
	exhausted := false
	for i, role := range roleList {
		switch role {
		case "system", "developer":
			if system == "" {
				probes++
				system = contentSignatureAt(storage, path, i)
			}
		case "user":
			if firstUser == "" {
				probes++
				firstUser = contentSignatureAt(storage, path, i)
			}
		}
		if system != "" && firstUser != "" {
			break
		}
		if probes >= affinitySignatureMaxProbe {
			exhausted = true
			break
		}
	}
	if system == "" && firstUser == "" {
		return ""
	}
	// 探测预算耗尽时只看到了一半签名（例如命中了 system、后面的 user 一直为空）：
	// 拿半截签名当键，会让「同一 system、首条 user 各不同」的对话全撞到一条渠道，
	// 与「超过上限就放弃派生」一致，这里直接退回无亲和。
	if exhausted {
		return ""
	}
	digest := common.Sha1([]byte(system + "\x00" + firstUser))
	return digest[:affinityHashHexLen]
}

// deriveAffinityKeyByDecoding 是派生键的可行版本：把整个消息数组解成结构体再逐条签名。
// 只在数组里出现畸形元素（缺 role、null、非对象）时走：那时投影会压缩数组、索引无法对齐。
// 这段与改用投影前的实现等价，不要单独“优化”。
func deriveAffinityKeyByDecoding(storage common.BodyStorage, path string) string {
	values, err := common.ReadBodyJSONFields(storage, path)
	if err != nil || len(values) == 0 || !values[0].Exists() || !values[0].IsArray() {
		return ""
	}
	var msgs []struct {
		Role    string            `json:"role"`
		Content common.RawMessage `json:"content"`
	}
	if err := common.UnmarshalJsonStr(values[0].Raw, &msgs); err != nil {
		return ""
	}
	var system, firstUser string
	for _, m := range msgs {
		switch m.Role {
		case "system", "developer":
			if system == "" {
				system = contentSignature(string(m.Content))
			}
		case "user":
			if firstUser == "" {
				firstUser = contentSignature(string(m.Content))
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

// contentSignatureAt 按索引取单条消息的 content 再签名。
// 每次查询会扫描一遍 body，但只拷回这一条 content；调用次数等于「签名仍为空时继续找」的次数。
func contentSignatureAt(storage common.BodyStorage, path string, idx int) string {
	values, err := common.ReadBodyJSONFields(storage, path+"."+strconv.Itoa(idx)+".content")
	if err != nil || len(values) == 0 || !values[0].Exists() {
		return ""
	}
	return contentSignature(values[0].Raw)
}

// contentSignature 取单条消息 content 的会话级稳定签名。
//
// 多模态 part 只入 "[type]" 占位、不进内容摘要：同一张图的 URL 逐轮可能变化
// （签名 URL / 重新编码的 base64），内容入键会让键随轮漂移、粘性名存实亡。
// 占位仍能区分「有无图片 / 图片数量」。
func contentSignature(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "null" {
		return ""
	}
	if s[0] == '"' {
		var str string
		if common.UnmarshalJsonStr(s, &str) != nil {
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
	if common.UnmarshalJsonStr(s, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		// 带 text 字段的片段都是正文：`text`（chat）与 `input_text` / `output_text`（Responses）
		// 类型名不同，只看 type=="text" 会让 Responses 的正文全部退化成占位、同一 system 下的
		// 不同对话撞到同一个键。
		if p.Text != "" || p.Type == "" || p.Type == "text" {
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
