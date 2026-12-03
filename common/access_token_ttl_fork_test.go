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
}
