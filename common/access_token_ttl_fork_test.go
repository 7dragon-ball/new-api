package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// [FORK] 验证 dashboard access_token 有效期可通过 ACCESS_TOKEN_TTL_MINUTES 配置。
func TestAccessTokenTTLMinutesFromEnv(t *testing.T) {
	previous := AccessTokenTTLMinutes
	t.Cleanup(func() {
		AccessTokenTTLMinutes = previous
	})

	t.Setenv("ACCESS_TOKEN_TTL_MINUTES", "120")
	initUserSessionSettings()
	assert.Equal(t, 120, AccessTokenTTLMinutes)

	t.Setenv("ACCESS_TOKEN_TTL_MINUTES", "invalid")
	initUserSessionSettings()
	assert.Equal(t, DefaultAccessTokenTTLMinutes, AccessTokenTTLMinutes)

	t.Setenv("ACCESS_TOKEN_TTL_MINUTES", "0")
	initUserSessionSettings()
	assert.Equal(t, DefaultAccessTokenTTLMinutes, AccessTokenTTLMinutes)

	// 7 天上限内仍生效
	t.Setenv("ACCESS_TOKEN_TTL_MINUTES", "10080")
	initUserSessionSettings()
	assert.Equal(t, 10080, AccessTokenTTLMinutes)

	// 超过上限（会溢出为负有效期）回退默认，避免签发立即过期的 token
	t.Setenv("ACCESS_TOKEN_TTL_MINUTES", "200000000")
	initUserSessionSettings()
	assert.Equal(t, DefaultAccessTokenTTLMinutes, AccessTokenTTLMinutes)
}
