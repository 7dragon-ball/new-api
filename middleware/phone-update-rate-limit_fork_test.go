package middleware

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPhoneUpdateQuotaLimitsUserAndIP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redisServer, _ := useRateLimitMiniRedis(t)

	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.GET("/phone", func(c *gin.Context) {
		userId, err := strconv.Atoi(c.Query("user"))
		require.NoError(t, err)
		c.Set("id", userId)
		if allowed, retryAfter := TakePhoneUpdateQuota(c); !allowed {
			if retryAfter > 0 {
				c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
			}
			c.Status(http.StatusTooManyRequests)
			return
		}
		c.Status(http.StatusNoContent)
	})

	const remoteAddr = "198.51.100.80:12345"
	take := func(userId int) int {
		return performRateLimitRequest(router, "/phone?user="+strconv.Itoa(userId), remoteAddr).Code
	}

	for range phoneUpdateMaxRequests {
		require.Equal(t, http.StatusNoContent, take(1))
	}
	rejected := performRateLimitRequest(router, "/phone?user=1", remoteAddr)
	assert.Equal(t, http.StatusTooManyRequests, rejected.Code)
	assert.NotEmpty(t, rejected.Header().Get("Retry-After"), "限流响应应带 Retry-After")
	ipCount, err := redisServer.Get(redisIPRateLimitKey(phoneUpdateRateLimitMark, "198.51.100.80"))
	require.NoError(t, err)
	assert.Equal(t, strconv.Itoa(phoneUpdateMaxRequests), ipCount, "用户桶拒绝后不应再消耗 IP 额度")

	for userId := 2; userId <= 4; userId++ {
		for range phoneUpdateMaxRequests {
			require.Equal(t, http.StatusNoContent, take(userId))
		}
	}
	// 用户 1..4 各用 5 次，恰好占满 20 次 IP 额度；换新账号同样被拒。
	assert.Equal(t, http.StatusTooManyRequests, take(5))
}

func TestPhoneUpdateQuotaMemoryFallbackAppliesIPBucket(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousRedisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedisEnabled })
	ResetPhoneUpdateRateLimitForTest()

	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.GET("/phone", func(c *gin.Context) {
		userId, err := strconv.Atoi(c.Query("user"))
		require.NoError(t, err)
		c.Set("id", userId)
		if allowed, _ := TakePhoneUpdateQuota(c); !allowed {
			c.Status(http.StatusTooManyRequests)
			return
		}
		c.Status(http.StatusNoContent)
	})

	const remoteAddr = "198.51.100.81:12345"
	take := func(userId int) int {
		return performRateLimitRequest(router, "/phone?user="+strconv.Itoa(userId), remoteAddr).Code
	}

	for userId := 1; userId <= 4; userId++ {
		for range phoneUpdateMaxRequests {
			require.Equal(t, http.StatusNoContent, take(userId))
		}
	}
	assert.Equal(t, http.StatusTooManyRequests, take(5), "进程内回退同样要叠加 IP 维度")

	// 另一个 IP 不受影响，证明拒绝来自 IP 桶而不是全局计数。
	otherIP := "198.51.100.82:12345"
	response := performRateLimitRequest(router, "/phone?user=6", otherIP)
	assert.Equal(t, http.StatusNoContent, response.Code)
}
