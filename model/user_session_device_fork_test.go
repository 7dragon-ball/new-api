package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// [FORK] 二次验证登录（2FA/passkey 走同一函数）在同设备命中活跃会话时应复用旧行，
// 跳过新建与上限检查。
func TestCreateUserSessionFromLoginFlowReusesDeviceSession(t *testing.T) {
	setupUserSessionTest(t)
	createUserSessionTestUser(t, 9101, 1)
	now := time.Now().Unix()

	existing := newTestUserSession("device-reuse-existing", 9101, now)
	existing.DeviceID = "device-x"
	require.NoError(t, DB.Create(existing).Error)

	// 上限压到 1，若走新建分支必然失败，借此证明复用分支被走到。
	common.UserSessionActiveLimit = 1
	common.UserSessionIssuanceLimit = 1

	token, _, err := CreateAuthFlow(AuthFlowCreate{
		Purpose:   AuthFlowPurposeLoginVerification,
		UserId:    9101,
		Payload:   `{"auth_version":1,"login_method":"password"}`,
		ExpiresAt: time.Now().Add(time.Minute),
	})
	require.NoError(t, err)

	fresh := &UserSession{
		SID:             "device-reuse-new",
		UserID:          9101,
		Version:         1,
		UserAuthVersion: 1,
		Status:          UserSessionStatusActive,
		RefreshHash:     "rotated-hash",
		LoginMethod:     "password",
		IP:              "10.0.0.1",
		UserAgent:       "reuse-agent",
		DeviceID:        "device-x",
		CreatedAt:       now,
		LastActiveAt:    now,
		ExpiresAt:       now + 3600,
	}
	require.NoError(t, CreateUserSessionFromLoginFlow(token, fresh, func(*gorm.DB, *AuthFlow, *UserVerificationState) error {
		return nil
	}))

	assert.Equal(t, "device-reuse-existing", fresh.SID, "应复用命中设备的旧会话行")

	var count int64
	require.NoError(t, DB.Model(&UserSession{}).Where("user_id = ?", 9101).Count(&count).Error)
	assert.Equal(t, int64(1), count, "复用不应新增会话行")

	var row UserSession
	require.NoError(t, DB.Where("sid = ?", fresh.SID).First(&row).Error)
	assert.Equal(t, "rotated-hash", row.RefreshHash)
	assert.Equal(t, "10.0.0.1", row.IP)
}
