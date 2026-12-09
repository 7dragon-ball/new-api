package middleware

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"

	"github.com/gin-gonic/gin"
)

// [FORK] 自助改号限流。
//
// 每次真实改号尝试（含格式非法与字段冲突）都会写库或记审计，无限频次既能刷审计日志，
// 也能把限流层前的成本放大。这里按用户 ID 限制真正尝试改号的频率；回显请求
// （号码与当前值相同）由调用方排除，不消耗额度，避免整对象回填的客户端保存资料时被误伤。
//
// 用户桶之外再叠一层 IP 桶：自助注册默认开放，账号可再生，只按用户计数的桶挡不住
// 换账号刷。两层共用同一个 10 分钟窗口，且用户桶拒绝时不再消耗 IP 额度。
const (
	phoneUpdateRateLimitMark = "PU"
	phoneUpdateMaxRequests   = 5
	phoneUpdateIPMaxRequests = 20
	phoneUpdateDuration      = 600 // 10 分钟
)

var phoneUpdateRateLimiter common.InMemoryRateLimiter

// takePhoneQuotaBucket 对单个限流桶记账。Redis 可用时走固定窗口；否则回退进程内
// 滑动窗口——后者无法给出剩余窗口，以整个窗口作为等待上界。
func takePhoneQuotaBucket(c *gin.Context, redisKey string, memoryKey string, maxRequests int) (bool, int64) {
	if common.RedisEnabled {
		allowed, _, ttlSeconds, err := redisFixedWindowTake(
			c.Request.Context(),
			redisKey,
			maxRequests,
			phoneUpdateDuration,
		)
		if err == nil {
			if ttlSeconds <= 0 {
				ttlSeconds = phoneUpdateDuration
			}
			return allowed, ttlSeconds
		}
		logger.LogError(c.Request.Context(), common.LogText("phone update rate limit check failed (key=%s): %v", redisKey, err))
	}
	phoneUpdateRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	return phoneUpdateRateLimiter.Request(memoryKey, maxRequests, phoneUpdateDuration), phoneUpdateDuration
}

// TakePhoneUpdateQuota 返回是否放行，以及被拒时建议的等待秒数。
// 必须在认证中间件之后调用（依赖上下文里的用户 ID 与客户端 IP）。
func TakePhoneUpdateQuota(c *gin.Context) (bool, int64) {
	userId := c.GetInt("id")
	if userId == 0 {
		return false, phoneUpdateDuration
	}
	allowed, retryAfter := takePhoneQuotaBucket(
		c,
		redisUserRateLimitKey(phoneUpdateRateLimitMark, userId),
		fmt.Sprintf("%s:user:%d", phoneUpdateRateLimitMark, userId),
		phoneUpdateMaxRequests,
	)
	if !allowed {
		return false, retryAfter
	}
	return takePhoneQuotaBucket(
		c,
		redisIPRateLimitKey(phoneUpdateRateLimitMark, c.ClientIP()),
		fmt.Sprintf("%s:ip:%s", phoneUpdateRateLimitMark, c.ClientIP()),
		phoneUpdateIPMaxRequests,
	)
}

// ResetPhoneUpdateRateLimitForTest 清空进程内计数，仅供测试夹具使用。
func ResetPhoneUpdateRateLimitForTest() {
	phoneUpdateRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	phoneUpdateRateLimiter.Reset()
}
