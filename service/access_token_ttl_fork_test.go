package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// [FORK] 上游把 dashboard access_token 有效期硬编码为 15 分钟。此用例锁定
// IssueAccessToken 实际签发的 exp 取自可配置的 common.AccessTokenTTLMinutes，
// 防止签发路径被回退成常量（那是 common 侧 env 用例覆盖不到的）。
func TestIssueAccessTokenUsesConfiguredTTLMinutes(t *testing.T) {
	useTestSessionSecret(t)
	previous := common.AccessTokenTTLMinutes
	t.Cleanup(func() { common.AccessTokenTTLMinutes = previous })

	identity := AuthIdentity{UserID: 42, SessionID: "session-ttl", UserAuthVersion: 1, SessionVersion: 1}

	for _, minutes := range []int{5, 120} {
		common.AccessTokenTTLMinutes = minutes
		before := time.Now()
		token, _, err := IssueAccessToken(identity)
		require.NoError(t, err)

		claims := &authClaims{}
		_, _, err = jwt.NewParser().ParseUnverified(token, claims)
		require.NoError(t, err)
		require.NotNil(t, claims.ExpiresAt)

		assert.InDelta(t, (time.Duration(minutes) * time.Minute).Seconds(), claims.ExpiresAt.Time.Sub(before).Seconds(), 5,
			"access token exp must follow ACCESS_TOKEN_TTL_MINUTES=%d", minutes)
	}
}
