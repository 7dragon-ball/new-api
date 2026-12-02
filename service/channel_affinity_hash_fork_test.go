package service

// [FORK] gjson_hash（对话前缀哈希）与 scope_source（作用域段）的取值语义测试。
// 实现见 channel_affinity_hash_fork.go 与 channel_affinity.go 中的 // [FORK] 段。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// affinityCtx 造带请求体的 gin 上下文；body storage 在清理里释放。
func affinityCtx(t *testing.T, body string) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	return c
}

func hashSrc() operation_setting.ChannelAffinityKeySource {
	return operation_setting.ChannelAffinityKeySource{Type: "gjson_hash", Path: "messages"}
}

const convA = `{"messages":[{"role":"system","content":"You are a helper."},{"role":"user","content":"hi"}]}`

func TestDeriveAffinityKey_StableAndDistinct(t *testing.T) {
	first := extractChannelAffinityValue(affinityCtx(t, convA), hashSrc())
	require.Len(t, first, 16, "必须是 16 位 hex")

	// 多轮追加历史 → 键不变（这是整个方案的核心前提）
	longer := `{"messages":[{"role":"system","content":"You are a helper."},{"role":"user","content":"hi"},` +
		`{"role":"assistant","content":"hello"},{"role":"user","content":"more"}]}`
	require.Equal(t, first, extractChannelAffinityValue(affinityCtx(t, longer), hashSrc()),
		"追加历史不得改变键")

	// 同一 agent 的另一对话（system 相同、首条 user 不同）→ 必须不同
	otherConv := `{"messages":[{"role":"system","content":"You are a helper."},{"role":"user","content":"different"}]}`
	require.NotEqual(t, first, extractChannelAffinityValue(affinityCtx(t, otherConv), hashSrc()))
}

func TestDeriveAffinityKey_DifferentConversationsSameSystem(t *testing.T) {
	// 同一 system、不同首条 user 必须派生出不同键
	base := `{"messages":[{"role":"system","content":"sys"},{"role":"user","content":"%s"}]}`
	a := extractChannelAffinityValue(affinityCtx(t, strings.Replace(base, "%s", "task one", 1)), hashSrc())
	b := extractChannelAffinityValue(affinityCtx(t, strings.Replace(base, "%s", "task two", 1)), hashSrc())
	require.NotEqual(t, a, b)
	require.Len(t, a, 16)
}

func TestDeriveAffinityKey_DifferentSystemSameUser(t *testing.T) {
	// 同一首条 user、不同 system 必须派生出不同键：只取 user 会让「换了 system 的同一句话」撞键
	base := `{"messages":[{"role":"system","content":"%s"},{"role":"user","content":"hi"}]}`
	a := extractChannelAffinityValue(affinityCtx(t, strings.Replace(base, "%s", "sys one", 1)), hashSrc())
	b := extractChannelAffinityValue(affinityCtx(t, strings.Replace(base, "%s", "sys two", 1)), hashSrc())
	require.NotEqual(t, a, b)
}

func TestDeriveAffinityKey_CustomPath(t *testing.T) {
	// key_sources[].path 生效：Responses 风格的 input 数组与 messages 走同一套语义
	inputSrc := operation_setting.ChannelAffinityKeySource{Type: "gjson_hash", Path: "input"}
	onlyInput := `{"input":[{"role":"system","content":"sys"},{"role":"user","content":"hi"}]}`
	mixed := `{"input":[{"role":"system","content":"sys"},{"role":"user","content":"hi"}],` +
		`"messages":[{"role":"system","content":"other sys"},{"role":"user","content":"other"}]}`

	want := extractChannelAffinityValue(affinityCtx(t, onlyInput), inputSrc)
	require.Len(t, want, 16)
	require.Equal(t, want, extractChannelAffinityValue(affinityCtx(t, mixed), inputSrc),
		"path=input 必须取 input 数组")
	require.NotEqual(t, want, extractChannelAffinityValue(affinityCtx(t, mixed), hashSrc()),
		"默认 path 仍是 messages，不得被 input 顶掉")
}

// 消息数组里出现畸形元素（缺 role、null、非对象）时，gjson 投影会跳过它们、结果数组变短，
// 按投影索引去取 content 会取错消息。这里固化为旧实现（整段解码）的结果。
func TestDeriveAffinityKey_MalformedElements(t *testing.T) {
	// SHA1("\x00u") 前 16 hex：无 system、首条 user 为 "u" 时的值（与旧实现一致）
	const noSystemUserU = "a6875b5b5f29d4d1"

	require.Equal(t, noSystemUserU,
		extractChannelAffinityValue(affinityCtx(t, `{"messages":[{"content":"x"},{"role":"user","content":"u"}]}`), hashSrc()),
		"缺 role 的元素必须按原索引跳过，不得取它的 content")
	require.Equal(t, noSystemUserU,
		extractChannelAffinityValue(affinityCtx(t, `{"messages":[null,{"role":"user","content":"u"}]}`), hashSrc()))
	// 元素是字符串时整段解码失败，与旧实现一样不派生键
	require.Empty(t, extractChannelAffinityValue(affinityCtx(t, `{"messages":["oops",{"role":"user","content":"u"}]}`), hashSrc()))
}

func TestDeriveAffinityKey_ProbeLimit(t *testing.T) {
	// 探测次数有上限：一串空 content 后跟着真正的首条内容时，超过上限就放弃派生（退回无亲和），
	// 不得为了找签名无限次扫 body。
	body := func(empties int) string {
		var b strings.Builder
		b.WriteString(`{"messages":[`)
		for i := 0; i < empties; i++ {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(`{"role":"user","content":""}`)
		}
		if empties > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"role":"user","content":"real"}]}`)
		return b.String()
	}

	withinLimit := extractChannelAffinityValue(affinityCtx(t, body(3)), hashSrc())
	require.Len(t, withinLimit, 16)

	require.Empty(t, extractChannelAffinityValue(affinityCtx(t, body(affinitySignatureMaxProbe)), hashSrc()))

	// system 已命中（占掉 1 次探测），随后一直空 content 直到预算耗尽：此时只有 system 的半截签名，
	// 拿它当键会让「同一 system、首条 user 各不同」的对话全部撞在一起，必须同样放弃派生。
	systemThenEmpties := func(empties int) string {
		var b strings.Builder
		b.WriteString(`{"messages":[{"role":"system","content":"same sys"}`)
		for i := 0; i < empties; i++ {
			b.WriteString(`,{"role":"user","content":""}`)
		}
		b.WriteString(`,{"role":"user","content":"real"}]}`)
		return b.String()
	}
	// 少一条空消息时预算还够扫到那条真正的 user → 仍派生键（确认收敛点是预算耗尽，而非「只有 system 就不派生」）
	require.Len(t, extractChannelAffinityValue(affinityCtx(t, systemThenEmpties(affinitySignatureMaxProbe-2)), hashSrc()), 16)
	require.Empty(t, extractChannelAffinityValue(affinityCtx(t, systemThenEmpties(affinitySignatureMaxProbe-1)), hashSrc()))
}

func TestDeriveAffinityKey_EmptyContentFallsThrough(t *testing.T) {
	// 首条 system/user 的 content 为空时必须继续往后找，不能把空签名当成会话键
	body := `{"messages":[{"role":"system","content":null},{"role":"system","content":"real sys"},` +
		`{"role":"user","content":""},{"role":"user","content":"real user"}]}`
	skipped := extractChannelAffinityValue(affinityCtx(t, body), hashSrc())
	plain := extractChannelAffinityValue(affinityCtx(t, `{"messages":[{"role":"system","content":"real sys"},{"role":"user","content":"real user"}]}`), hashSrc())
	require.Equal(t, plain, skipped)
}

func TestDeriveAffinityKey_PartialMessages(t *testing.T) {
	onlySystem := `{"messages":[{"role":"system","content":"sys only"}]}`
	onlyUser := `{"messages":[{"role":"user","content":"user only"}]}`
	for _, body := range []string{onlySystem, onlyUser} {
		got := extractChannelAffinityValue(affinityCtx(t, body), hashSrc())
		require.Len(t, got, 16, body)
		// 确定性
		require.Equal(t, got, extractChannelAffinityValue(affinityCtx(t, body), hashSrc()))
	}
}

func TestDeriveAffinityKey_ResponsesInputParts(t *testing.T) {
	// path=input 时 Responses 的正文在 {type:input_text,text:...} 片段里，不是 content 字符串。
	// 只看 type=="text" 会把它当成纯占位，同一 system 下所有对话撞到同一个键。
	inputSrc := operation_setting.ChannelAffinityKeySource{Type: "gjson_hash", Path: "input"}
	withText := func(text string) string {
		return `{"input":[{"role":"system","content":"sys"},{"role":"user","content":[` +
			`{"type":"input_text","text":"` + text + `"}]}]}`
	}
	a := extractChannelAffinityValue(affinityCtx(t, withText("task one")), inputSrc)
	b := extractChannelAffinityValue(affinityCtx(t, withText("task two")), inputSrc)
	require.Len(t, a, 16)
	require.NotEqual(t, a, b, "input_text 正文必须参与签名，否则同一 system 下不同对话撞键")

	// 修文本时不得把图片内容拉进签名：input_image 的 URL 逐轮可能变（签名 URL / 重新编码）
	withImage := func(url string) string {
		return `{"input":[{"role":"user","content":[{"type":"input_text","text":"describe"},` +
			`{"type":"input_image","image_url":"` + url + `"}]}]}`
	}
	imgA := extractChannelAffinityValue(affinityCtx(t, withImage("https://x/a.png?sig=1")), inputSrc)
	imgB := extractChannelAffinityValue(affinityCtx(t, withImage("https://x/a.png?sig=2")), inputSrc)
	require.Len(t, imgA, 16)
	require.Equal(t, imgA, imgB, "input_image 的 URL 变化不得改变键")
}

func TestDeriveAffinityKey_NoMessages(t *testing.T) {
	for _, body := range []string{`{}`, `{"messages":[]}`, `{"messages":null}`, `{"messages":"x"}`, `not json`} {
		require.Equal(t, "", extractChannelAffinityValue(affinityCtx(t, body), hashSrc()), body)
	}
}

func TestDeriveAffinityKey_ImageURLChanges(t *testing.T) {
	// Review Focus 第 3 条：多模态图片 URL 每轮变化，键不得漂移
	tpl := `{"messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image_url","image_url":{"url":"%s"}}]}]}`
	a := extractChannelAffinityValue(affinityCtx(t, strings.Replace(tpl, "%s", "https://x/a.png?sig=1", 1)), hashSrc())
	b := extractChannelAffinityValue(affinityCtx(t, strings.Replace(tpl, "%s", "https://x/a.png?sig=2", 1)), hashSrc())
	require.Len(t, a, 16)
	require.Equal(t, a, b, "图片 URL 变化不得改变键")

	// 但「有图」与「无图」必须区分
	noImg := `{"messages":[{"role":"user","content":[{"type":"text","text":"describe"}]}]}`
	require.NotEqual(t, a, extractChannelAffinityValue(affinityCtx(t, noImg), hashSrc()))
}

func TestDeriveAffinityKey_OversizedBody(t *testing.T) {
	// 强制走磁盘存储，覆盖 outline 回填 Raw 的路径
	previous := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })

	body := `{"messages":[{"role":"system","content":"` + strings.Repeat("A", 8000) + `"},` +
		`{"role":"user","content":"go"}]}`
	got := extractChannelAffinityValue(affinityCtx(t, body), hashSrc())
	require.Len(t, got, 16, "磁盘存储路径也必须取到内容")
}

func TestExtractChannelAffinityValue_GjsonUnchanged(t *testing.T) {
	// 回归：gjson 语义不得被 helper 抽取改变
	c := affinityCtx(t, `{"a":"x","n":0,"b":false,"o":{"k":1}}`)
	for _, tc := range []struct{ path, want string }{
		{"a", "x"}, {"n", "0"}, {"b", "false"}, {"o", `{"k":1}`}, {"absent", ""},
	} {
		require.Equal(t, tc.want, extractChannelAffinityValue(c,
			operation_setting.ChannelAffinityKeySource{Type: "gjson", Path: tc.path}), tc.path)
	}
}

func scopeSrc(key string) operation_setting.ChannelAffinityKeySource {
	return operation_setting.ChannelAffinityKeySource{Type: "context_int", Key: key}
}

// 两个不同用户、完全相同的 body → 键必须不同。
func TestScopeSource_SeparatesUsers(t *testing.T) {
	// 注意：这里模拟的是**鉴权中间件写入的上下文**（"id" 来自 token.UserId、""token_id" 来自 token.Id），
	// 不是客户端传参——真实链路上客户端只能提供 Authorization 里的密钥，两个值由服务端查表得出（调研 §9.2.1）。
	mk := func(userID, tokenID int) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("id", userID)
		c.Set("token_id", tokenID)
		return c
	}
	rule := operation_setting.ChannelAffinityRule{Name: "r", IncludeRuleName: true}
	a := buildChannelAffinityCacheKeySuffix(rule, "m", "g", "same-value", extractChannelAffinityValue(mk(7, 1), scopeSrc("id")))
	b := buildChannelAffinityCacheKeySuffix(rule, "m", "g", "same-value", extractChannelAffinityValue(mk(8, 2), scopeSrc("id")))
	require.NotEqual(t, a, b, "不同用户必须落不同键")
}

// scope 非空时键里带长度前缀（`<len>:<value>`），与 affinityValue 段不会因 ":" 混淆。
// 注意：三个 Include* 必须显式写 true，零值 false 时这四段一个都不会拼进去（只有 affinityValue 自己）。
func TestScopeSource_EmptyKeepsLegacyKey(t *testing.T) {
	rule := operation_setting.ChannelAffinityRule{
		Name: "r", IncludeRuleName: true, IncludeModelName: true, IncludeUsingGroup: true,
	}
	require.Equal(t, "r:m:g:v", buildChannelAffinityCacheKeySuffix(rule, "m", "g", "v", ""))
	// scope 非空时必须插在 affinityValue 之前，且带长度前缀
	require.Equal(t, "r:m:g:1:7:v", buildChannelAffinityCacheKeySuffix(rule, "m", "g", "v", "7"))
	// 只开 IncludeRuleName 时，旧实现与新增 scope 的差异仅限于 scope 那一段
	onlyRule := operation_setting.ChannelAffinityRule{Name: "r", IncludeRuleName: true}
	require.Equal(t, "r:v", buildChannelAffinityCacheKeySuffix(onlyRule, "m", "g", "v", ""))
	require.Equal(t, "r:1:7:v", buildChannelAffinityCacheKeySuffix(onlyRule, "m", "g", "v", "7"))
	// scope 含 ":" 时不同 (scope, value) 对不得拼出同一个后缀
	require.NotEqual(t,
		buildChannelAffinityCacheKeySuffix(onlyRule, "m", "g", "c", "a:b"),
		buildChannelAffinityCacheKeySuffix(onlyRule, "m", "g", "b:c", "a"))
}

// playground：UserAuth 写 "id"，tempToken 的 Id 是 0 → 必须靠 "id" 拿到 scope。
func TestScopeSource_PlaygroundStillScoped(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("id", 7)
	c.Set("token_id", 0) // controller/playground.go:52 的 tempToken 没有 Id
	require.Equal(t, "7", extractChannelAffinityValue(c, scopeSrc("id")))
	require.Equal(t, "", extractChannelAffinityValue(c, scopeSrc("token_id")),
		"钉住它为什么不能用：playground 上 token_id 恒 0 → context_int 返回空串")
}
