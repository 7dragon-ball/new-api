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
	// Review Focus 第 5 条：同一 system、不同首条 user 必须派生出不同键
	base := `{"messages":[{"role":"system","content":"sys"},{"role":"user","content":"%s"}]}`
	a := extractChannelAffinityValue(affinityCtx(t, strings.Replace(base, "%s", "task one", 1)), hashSrc())
	b := extractChannelAffinityValue(affinityCtx(t, strings.Replace(base, "%s", "task two", 1)), hashSrc())
	require.NotEqual(t, a, b)
	require.Len(t, a, 16)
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
