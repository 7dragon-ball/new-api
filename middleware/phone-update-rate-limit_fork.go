package middleware

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"

	"github.com/gin-gonic/gin"
)

// [FORK] 自助改号限流。
//
// PHONE_TAKEN 会把「号码是否已注册」告诉任意登录用户，逐个提交即可枚举注册状态。
// 这里按用户 ID 限制真正尝试改号的频率；回显请求（号码与当前值相同）由调用方排除，
// 不消耗额度，避免整对象回填的客户端保存资料时被误伤。
const (
	phoneUpdateRateLimitMark = "PU"
	phoneUpdateMaxRequests   = 5
	phoneUpdateDuration      = 600 // 10 分钟
)

var phoneUpdateRateLimiter common.InMemoryRateLimiter

// TakePhoneUpdateQuota 返回是否放行，以及被拒时建议的等待秒数。
// 必须在认证中间件之后调用（依赖上下文里的用户 ID）。
func TakePhoneUpdateQuota(c *gin.Context) (bool, int64) {
	userId := c.GetInt("id")
	if userId == 0 {
		return false, phoneUpdateDuration
	}
	key := redisUserRateLimitKey(phoneUpdateRateLimitMark, userId)
	if common.RedisEnabled {
		allowed, _, ttlSeconds, err := redisFixedWindowTake(
			c.Request.Context(),
			key,
			phoneUpdateMaxRequests,
			phoneUpdateDuration,
		)
		if err == nil {
			if ttlSeconds <= 0 {
				ttlSeconds = phoneUpdateDuration
			}
			return allowed, ttlSeconds
		}
		logger.LogError(c.Request.Context(), common.LogText("phone update rate limit check failed (user=%d): %v", userId, err))
	}
	phoneUpdateRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	allowed := phoneUpdateRateLimiter.Request(
		fmt.Sprintf("%s:user:%d", phoneUpdateRateLimitMark, userId),
		phoneUpdateMaxRequests,
		phoneUpdateDuration,
	)
	return allowed, phoneUpdateDuration
}

// ResetPhoneUpdateRateLimitForTest 清空进程内计数，仅供测试夹具使用。
func ResetPhoneUpdateRateLimitForTest() {
	phoneUpdateRateLimiter = common.InMemoryRateLimiter{}
	phoneUpdateRateLimiter.Init(common.RateLimitKeyExpirationDuration)
}
