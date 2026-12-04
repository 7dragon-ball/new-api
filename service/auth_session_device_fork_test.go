package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// [FORK] 同用户同设备重复登录只应复用同一行会话，不再新增 user_sessions。
func TestCreateLoginSessionWithDeviceReusesSession(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)

	first, err := CreateLoginSessionWithDevice(user.Id, "password", "1.2.3.4", "agent-a", "device-a")
	require.NoError(t, err)
	sid := first.Session.SID

	var count int64
	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&count).Error)
	require.Equal(t, int64(1), count)

	second, err := CreateLoginSessionWithDevice(user.Id, "passkey", "1.2.3.5", "agent-b", "device-a")
	require.NoError(t, err)
	assert.Equal(t, sid, second.Session.SID, "同设备应复用同一会话行")
	assert.NotEqual(t, first.RefreshToken, second.RefreshToken, "复用时应轮换 refresh 凭证")
	assert.Equal(t, "passkey", second.Session.LoginMethod, "复用应记录本次登录方式，供登录审计使用")

	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&count).Error)
	assert.Equal(t, int64(1), count, "复用不应新增会话行")

	var row model.UserSession
	require.NoError(t, model.DB.Where("sid = ?", sid).First(&row).Error)
	assert.Equal(t, "device-a", row.DeviceID)
	assert.Equal(t, "1.2.3.5", row.IP, "复用应刷新最近一次登录的 IP")
	assert.Equal(t, "passkey", row.LoginMethod, "复用应把行内登录方式更新为本次方式")
}

// [FORK] 超过列宽的 device_id 必须归一后再查询，否则查询值与入库截断值不一致，复用永远命中不了。
func TestCreateLoginSessionWithDeviceNormalizesLongDeviceID(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	deviceID := strings.Repeat("d", 80)

	first, err := CreateLoginSessionWithDevice(user.Id, "password", "127.0.0.1", "agent", deviceID)
	require.NoError(t, err)
	second, err := CreateLoginSessionWithDevice(user.Id, "password", "127.0.0.1", "agent", deviceID)
	require.NoError(t, err)

	assert.Equal(t, first.Session.SID, second.Session.SID, "超长 device_id 归一后仍应复用同一会话行")
	var count int64
	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&count).Error)
	assert.Equal(t, int64(1), count, "归一后不应重复插入会话行")

	var row model.UserSession
	require.NoError(t, model.DB.Where("sid = ?", first.Session.SID).First(&row).Error)
	assert.Equal(t, strings.Repeat("d", 64), row.DeviceID, "device_id 应按 varchar(64) 截断入库")
}

// [FORK] 认证版本变化（改密、强制下线）后，旧设备会话不得被复用，必须新建。
func TestCreateLoginSessionWithDeviceIgnoresStaleAuthVersion(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)

	first, err := CreateLoginSessionWithDevice(user.Id, "password", "127.0.0.1", "agent", "device-a")
	require.NoError(t, err)

	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).
		Update("auth_version", user.AuthVersion+1).Error)

	second, err := CreateLoginSessionWithDevice(user.Id, "password", "127.0.0.1", "agent", "device-a")
	require.NoError(t, err)

	assert.NotEqual(t, first.Session.SID, second.Session.SID, "认证版本不一致的旧会话不得复用")
	var count int64
	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&count).Error)
	assert.Equal(t, int64(2), count, "认证版本变化后应新建会话行")
}

// [FORK] 复用不占配额：上限已满时同设备仍能登录，换设备才会被拒。
func TestCreateLoginSessionWithDeviceReuseSkipsLimits(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	common.UserSessionActiveLimit = 1
	common.UserSessionIssuanceLimit = 1

	_, err := CreateLoginSessionWithDevice(user.Id, "password", "127.0.0.1", "agent", "device-a")
	require.NoError(t, err)

	_, err = CreateLoginSessionWithDevice(user.Id, "password", "127.0.0.1", "agent", "device-a")
	require.NoError(t, err, "同设备复用应跳过活跃/签发上限")

	_, err = CreateLoginSessionWithDevice(user.Id, "password", "127.0.0.1", "agent", "device-b")
	assert.ErrorIs(t, err, model.ErrUserSessionLimit, "不同设备仍受上限约束")
}

// [FORK] 不带 device_id 的旧调用保持每次新建的行为。
func TestCreateLoginSessionWithoutDeviceAlwaysInserts(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)

	first, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "agent")
	require.NoError(t, err)
	second, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "agent")
	require.NoError(t, err)

	assert.NotEqual(t, first.Session.SID, second.Session.SID)
	var count int64
	require.NoError(t, model.DB.Model(&model.UserSession{}).Count(&count).Error)
	assert.Equal(t, int64(2), count)
}
