package model

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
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
	reused, err := CreateUserSessionFromLoginFlow(token, fresh, func(*gorm.DB, *AuthFlow, *UserVerificationState) error {
		return nil
	})
	require.NoError(t, err)
	require.True(t, reused, "应命中同设备复用分支")

	assert.Equal(t, "device-reuse-existing", fresh.SID, "应复用命中设备的旧会话行")

	var count int64
	require.NoError(t, DB.Model(&UserSession{}).Where("user_id = ?", 9101).Count(&count).Error)
	assert.Equal(t, int64(1), count, "复用不应新增会话行")

	var row UserSession
	require.NoError(t, DB.Where("sid = ?", fresh.SID).First(&row).Error)
	assert.Equal(t, "rotated-hash", row.RefreshHash)
	assert.Equal(t, "10.0.0.1", row.IP)
	// 复用不得保留 previous 宽限：旧凭证重放只能判为无效，不能按重放吊销整行。
	assert.Empty(t, row.PreviousRefreshHash)
	assert.Zero(t, row.PreviousValidUntil)
}

// [FORK] 复用登录后，登录前的 refresh 凭证无论何时重放都只能判为无效，不得按重放吊销复用后的会话。
// 回归：复用与旧会话共用同一行，若保留 previous 宽限，旧凭证在宽限期外重放会把刚登录成功的会话一起登出。
func TestReuseUserSessionClearsPreviousRefreshCredential(t *testing.T) {
	setupUserSessionTest(t)
	createUserSessionTestUser(t, 9108, 1)
	now := time.Now().Unix()

	row := newTestUserSession("reuse-clears-previous", 9108, now)
	row.DeviceID = "device-cleared"
	require.NoError(t, DB.Create(row).Error)
	staleHash := row.RefreshHash
	session := *row

	firstHash := strings.Repeat("f", 64)
	require.NoError(t, ReuseUserSession(&session, "password", firstHash, "10.0.0.11", "clear-agent", "device-cleared", now+1, now+3600))
	secondHash := strings.Repeat("a", 64)
	require.NoError(t, ReuseUserSession(&session, "password", secondHash, "10.0.0.12", "clear-agent", "device-cleared", now+2, now+3600))

	var stored UserSession
	require.NoError(t, DB.Where("sid = ?", row.SID).First(&stored).Error)
	require.Empty(t, stored.PreviousRefreshHash)
	require.Zero(t, stored.PreviousValidUntil)

	_, err := RotateUserSessionRefresh(9108, row.SID, staleHash, strings.Repeat("b", 64), now+120, 30*time.Second)
	require.ErrorIs(t, err, ErrUserSessionRefreshInvalid)

	require.NoError(t, DB.Where("sid = ?", row.SID).First(&stored).Error)
	require.Equal(t, UserSessionStatusActive, stored.Status)
	require.Equal(t, secondHash, stored.RefreshHash)
}

// [FORK] 设备旧会话的认证版本与本次登录不一致（如改密后）时不得复用，必须新建会话行。
func TestCreateUserSessionFromLoginFlowSkipsStaleDeviceSession(t *testing.T) {
	setupUserSessionTest(t)
	createUserSessionTestUser(t, 9102, 2)
	now := time.Now().Unix()

	existing := newTestUserSession("stale-device-existing", 9102, now)
	existing.DeviceID = "device-y"
	existing.UserAuthVersion = 1
	require.NoError(t, DB.Create(existing).Error)

	token, _, err := CreateAuthFlow(AuthFlowCreate{
		Purpose:   AuthFlowPurposeLoginVerification,
		UserId:    9102,
		Payload:   `{"auth_version":2,"login_method":"password"}`,
		ExpiresAt: time.Now().Add(time.Minute),
	})
	require.NoError(t, err)

	fresh := &UserSession{
		SID:             "stale-device-new",
		UserID:          9102,
		Version:         1,
		UserAuthVersion: 2,
		Status:          UserSessionStatusActive,
		RefreshHash:     "fresh-hash",
		LoginMethod:     "password",
		IP:              "10.0.0.2",
		UserAgent:       "stale-agent",
		DeviceID:        "device-y",
		CreatedAt:       now,
		LastActiveAt:    now,
		ExpiresAt:       now + 3600,
	}
	reused, err := CreateUserSessionFromLoginFlow(token, fresh, func(*gorm.DB, *AuthFlow, *UserVerificationState) error {
		return nil
	})
	require.NoError(t, err)
	require.False(t, reused, "认证版本不一致时不得复用")

	assert.Equal(t, "stale-device-new", fresh.SID, "认证版本不一致的旧设备会话不得复用")
	var count int64
	require.NoError(t, DB.Model(&UserSession{}).Where("user_id = ?", 9102).Count(&count).Error)
	assert.Equal(t, int64(2), count, "应新建会话行而不是复用旧行")
}

// [FORK] device_id 只在同一用户内生效：其他用户携带同一 device_id 不得命中并轮换别人的会话行。
func TestCreateUserSessionFromLoginFlowDoesNotReuseAcrossUsers(t *testing.T) {
	setupUserSessionTest(t)
	createUserSessionTestUser(t, 9103, 1)
	createUserSessionTestUser(t, 9104, 1)
	now := time.Now().Unix()

	other := newTestUserSession("other-user-existing", 9103, now)
	other.DeviceID = "device-shared"
	require.NoError(t, DB.Create(other).Error)

	token, _, err := CreateAuthFlow(AuthFlowCreate{
		Purpose:   AuthFlowPurposeLoginVerification,
		UserId:    9104,
		Payload:   `{"auth_version":1,"login_method":"password"}`,
		ExpiresAt: time.Now().Add(time.Minute),
	})
	require.NoError(t, err)

	fresh := &UserSession{
		SID:             "cross-user-new",
		UserID:          9104,
		Version:         1,
		UserAuthVersion: 1,
		Status:          UserSessionStatusActive,
		RefreshHash:     "cross-user-hash",
		LoginMethod:     "password",
		IP:              "10.0.0.3",
		UserAgent:       "cross-user-agent",
		DeviceID:        "device-shared",
		CreatedAt:       now,
		LastActiveAt:    now,
		ExpiresAt:       now + 3600,
	}
	reused, err := CreateUserSessionFromLoginFlow(token, fresh, func(*gorm.DB, *AuthFlow, *UserVerificationState) error {
		return nil
	})
	require.NoError(t, err)
	require.False(t, reused, "跨用户不得复用")

	assert.Equal(t, "cross-user-new", fresh.SID, "不得复用其他用户的会话")
	var otherRow UserSession
	require.NoError(t, DB.Where("sid = ?", "other-user-existing").First(&otherRow).Error)
	assert.Equal(t, other.RefreshHash, otherRow.RefreshHash, "其他用户的会话凭证不得被轮换")
}

// [FORK] 已退出（revoked）的同设备会话不得被复用，必须新建行。
func TestCreateUserSessionFromLoginFlowSkipsRevokedDeviceSession(t *testing.T) {
	setupUserSessionTest(t)
	createUserSessionTestUser(t, 9105, 1)
	now := time.Now().Unix()

	revoked := newTestUserSession("revoked-existing", 9105, now)
	revoked.DeviceID = "device-revoked"
	revoked.RevokedAt = now
	require.NoError(t, DB.Create(revoked).Error)

	token, _, err := CreateAuthFlow(AuthFlowCreate{
		Purpose:   AuthFlowPurposeLoginVerification,
		UserId:    9105,
		Payload:   `{"auth_version":1,"login_method":"password"}`,
		ExpiresAt: time.Now().Add(time.Minute),
	})
	require.NoError(t, err)

	fresh := &UserSession{
		SID:             "revoked-new",
		UserID:          9105,
		Version:         1,
		UserAuthVersion: 1,
		Status:          UserSessionStatusActive,
		RefreshHash:     "revoked-new-hash",
		LoginMethod:     "password",
		IP:              "10.0.0.4",
		UserAgent:       "revoked-agent",
		DeviceID:        "device-revoked",
		CreatedAt:       now,
		LastActiveAt:    now,
		ExpiresAt:       now + 3600,
	}
	reused, err := CreateUserSessionFromLoginFlow(token, fresh, func(*gorm.DB, *AuthFlow, *UserVerificationState) error {
		return nil
	})
	require.NoError(t, err)
	require.False(t, reused, "已吊销会话不得复用")

	assert.Equal(t, "revoked-new", fresh.SID, "已退出的会话不得被复用")
	var count int64
	require.NoError(t, DB.Model(&UserSession{}).Where("user_id = ?", 9105).Count(&count).Error)
	assert.Equal(t, int64(2), count, "应新建会话行")
}

// [FORK] 登录验证期间该设备的会话行已被另一条并发登录轮换时，本事务不得覆盖对方的 refresh 凭证。
// 回归 R1：复用必须基于进入事务前读到的快照做 CAS；若在事务内重读，读到的是并发登录已提交的
// 新 refresh_hash，CAS 必然成功，两条并发登录共用同一 SID，先返回者的凭证被后提交者覆盖。
func TestCreateUserSessionFromLoginFlowDoesNotOverwriteConcurrentReuse(t *testing.T) {
	setupUserSessionTest(t)
	createUserSessionTestUser(t, 9109, 1)
	now := time.Now().Unix()

	existing := newTestUserSession("device-race-existing", 9109, now)
	existing.DeviceID = "device-race"
	require.NoError(t, DB.Create(existing).Error)
	concurrentHash := strings.Repeat("e", 64)

	token, _, err := CreateAuthFlow(AuthFlowCreate{
		Purpose:   AuthFlowPurposeLoginVerification,
		UserId:    9109,
		Payload:   `{"auth_version":1,"login_method":"password"}`,
		ExpiresAt: time.Now().Add(time.Minute),
	})
	require.NoError(t, err)

	fresh := &UserSession{
		SID:             "device-race-new",
		UserID:          9109,
		Version:         1,
		UserAuthVersion: 1,
		Status:          UserSessionStatusActive,
		RefreshHash:     "race-rotated-hash",
		LoginMethod:     "password",
		IP:              "10.0.0.5",
		UserAgent:       "race-agent",
		DeviceID:        "device-race",
		CreatedAt:       now,
		LastActiveAt:    now,
		ExpiresAt:       now + 3600,
	}
	reused, err := CreateUserSessionFromLoginFlow(token, fresh, func(tx *gorm.DB, _ *AuthFlow, _ *UserVerificationState) error {
		// 模拟另一条并发登录在本事务提交前已提交对同一行的轮换：事务外快照的 hash 已过期。
		return tx.Model(&UserSession{}).Where("sid = ?", existing.SID).
			Update("refresh_hash", concurrentHash).Error
	})
	require.NoError(t, err)
	require.False(t, reused, "会话行已被并发登录轮换时必须回退新建")
	require.Equal(t, "device-race-new", fresh.SID, "冲突方应拿到属于自己的新 SID")

	var stored UserSession
	require.NoError(t, DB.Where("sid = ?", existing.SID).First(&stored).Error)
	require.Equal(t, concurrentHash, stored.RefreshHash, "不得覆盖并发登录下发的 refresh 凭证")

	nextHash := strings.Repeat("f", 64)
	rotated, err := RotateUserSessionRefresh(9109, existing.SID, concurrentHash, nextHash, now+1, 30*time.Second)
	require.NoError(t, err, "并发登录的 refresh 凭证必须仍能正常轮换")
	require.Equal(t, nextHash, rotated.RefreshHash)

	var count int64
	require.NoError(t, DB.Model(&UserSession{}).Where("user_id = ?", 9109).Count(&count).Error)
	require.Equal(t, int64(2), count, "冲突方应新建会话行而不是共用对方的 SID")
}

// [FORK] 并发复用 CAS 冲突不得二次轮换：失败方回退新建，先完成者的 refresh 凭证必须仍能正常轮换。
// 回归 R1：二次轮换会把先返回的凭证改写成 previous，宽限期内只能拿到 AUTH_REFRESH_RACE、
// 窗口外被当成重放吊销，浏览器保存到该凭证时整条会话被登出。
func TestReuseUserSessionDoesNotRotateTwiceOnConcurrentLogin(t *testing.T) {
	setupUserSessionTest(t)
	createUserSessionTestUser(t, 9106, 1)
	now := time.Now().Unix()

	row := newTestUserSession("cas-conflict", 9106, now)
	row.DeviceID = "device-cas"
	require.NoError(t, DB.Create(row).Error)

	// 两个并发登录读到同一行、同一个旧 hash。
	winner := *row
	loser := *row
	winnerHash := strings.Repeat("b", 64)
	require.NoError(t, ReuseUserSession(&winner, "password", winnerHash, "10.0.0.9", "cas-agent", "device-cas", now+1, now+3600))

	loserHash := strings.Repeat("c", 64)
	err := ReuseUserSession(&loser, "passkey", loserHash, "10.0.0.10", "cas-agent", "device-cas", now+2, now+3600)
	require.ErrorIs(t, err, ErrUserSessionInactive, "CAS 冲突应回退新建，而不是二次轮换")

	var stored UserSession
	require.NoError(t, DB.Where("sid = ?", row.SID).First(&stored).Error)
	assert.Equal(t, winnerHash, stored.RefreshHash, "失败方不得覆盖先完成者下发的 refresh 凭证")
	assert.Empty(t, stored.PreviousRefreshHash, "复用登录不保留 previous 宽限")

	// 先完成者的凭证必须能继续刷新，而不是只能收到 race。
	nextHash := strings.Repeat("d", 64)
	rotated, err := RotateUserSessionRefresh(9106, row.SID, winnerHash, nextHash, now+3, 30*time.Second)
	require.NoError(t, err)
	assert.Equal(t, nextHash, rotated.RefreshHash)
}

// [FORK] 会话行在读取后被并发删除时返回 ErrUserSessionInactive，由调用方回退新建，而不是让登录硬失败。
func TestReuseUserSessionTreatsDeletedRowAsInactive(t *testing.T) {
	setupUserSessionTest(t)
	createUserSessionTestUser(t, 9107, 1)
	now := time.Now().Unix()

	row := newTestUserSession("cas-deleted", 9107, now)
	require.NoError(t, DB.Create(row).Error)
	stale := *row
	require.NoError(t, DB.Where("sid = ?", row.SID).Delete(&UserSession{}).Error)

	err := ReuseUserSession(&stale, "password", strings.Repeat("d", 64), "10.0.0.10", "cas-agent", "device-cas", now+5, now+3600)
	require.ErrorIs(t, err, ErrUserSessionInactive)
}

// legacyUserSession 复制上游旧版 user_sessions 结构（不含 device_id），用于升级路径验证。
type legacyUserSession struct {
	SID                 string `gorm:"column:sid;type:varchar(64);primaryKey"`
	UserID              int    `gorm:"column:user_id;not null"`
	Version             int64  `gorm:"type:bigint;not null;default:1"`
	UserAuthVersion     int64  `gorm:"type:bigint;not null"`
	Status              string `gorm:"type:varchar(16);not null"`
	RefreshHash         string `gorm:"type:char(64);not null"`
	PreviousRefreshHash string `gorm:"type:varchar(64)"`
	PreviousValidUntil  int64  `gorm:"type:bigint;not null;default:0"`
	LoginMethod         string `gorm:"type:varchar(32);not null"`
	IP                  string `gorm:"type:varchar(64)"`
	UserAgent           string `gorm:"type:text"`
	CreatedAt           int64  `gorm:"column:created_at"`
	LastActiveAt        int64  `gorm:"type:bigint;not null;column:last_active_at"`
	ExpiresAt           int64  `gorm:"type:bigint;not null;column:expires_at"`
	RevokedAt           int64  `gorm:"type:bigint;not null;default:0;column:revoked_at"`
	RevokedReason       string `gorm:"type:varchar(64);column:revoked_reason"`
}

func (legacyUserSession) TableName() string { return "user_sessions" }

// [FORK] SQLite 升级路径：旧表 AutoMigrate 应新增 device_id 列与索引、保留存量数据，且重复迁移幂等。
func TestUserSessionDeviceIDUpgradeOnSQLite(t *testing.T) {
	previousDB := DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		DB = previousDB
		common.SetDatabaseTypes(previousMain, previousLog)
	})

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "device-upgrade.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	require.NoError(t, db.AutoMigrate(&legacyUserSession{}))
	now := time.Now().Unix()
	require.NoError(t, db.Create(&legacyUserSession{
		SID: "legacy-sid", UserID: 7, Version: 1, UserAuthVersion: 1, Status: "active",
		RefreshHash: strings.Repeat("a", 64), LoginMethod: "password", IP: "1.1.1.1",
		UserAgent: "old-agent", CreatedAt: now, LastActiveAt: now, ExpiresAt: now + 86400,
	}).Error)

	DB = db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, DB.AutoMigrate(&UserSession{}))
	require.NoError(t, DB.AutoMigrate(&UserSession{}))

	var columns []struct {
		Name string `gorm:"column:name"`
		Type string `gorm:"column:type"`
	}
	require.NoError(t, db.Raw(`PRAGMA table_info(user_sessions)`).Scan(&columns).Error)
	deviceType := ""
	for _, column := range columns {
		if column.Name == "device_id" {
			deviceType = column.Type
		}
	}
	require.Equal(t, "varchar(64)", deviceType)

	var indexes []struct {
		Name string `gorm:"column:name"`
	}
	require.NoError(t, db.Raw(`PRAGMA index_list(user_sessions)`).Scan(&indexes).Error)
	indexNames := make([]string, 0, len(indexes))
	for _, index := range indexes {
		indexNames = append(indexNames, index.Name)
	}
	require.Contains(t, indexNames, "idx_user_sessions_device_id")

	var legacy UserSession
	require.NoError(t, db.Where("sid = ?", "legacy-sid").First(&legacy).Error)
	require.Equal(t, int64(now), legacy.CreatedAt)
}

// [FORK] 真实库上的并发复用路径：refresh_hash 已被并发轮换时，复用应放弃该行交给调用方新建，
// 而不是二次轮换覆盖对方刚下发的凭证。
func assertReuseRejectsStaleHash(t *testing.T, db *gorm.DB, sid string, now int64) {
	t.Helper()
	var stored UserSession
	require.NoError(t, db.Where("sid = ?", sid).First(&stored).Error)
	stale := stored
	concurrentHash := strings.Repeat("d", 64)
	require.NoError(t, db.Model(&UserSession{}).Where("sid = ?", sid).
		Updates(map[string]any{"refresh_hash": concurrentHash}).Error)

	nextHash := strings.Repeat("e", 64)
	err := ReuseUserSession(&stale, "password", nextHash, "3.3.3.3", "retry-agent", stored.DeviceID, now+30, now+86400)
	require.ErrorIs(t, err, ErrUserSessionInactive)

	var after UserSession
	require.NoError(t, db.Where("sid = ?", sid).First(&after).Error)
	require.Equal(t, concurrentHash, after.RefreshHash, "并发轮换后的凭证不得被覆盖")
	require.Equal(t, stored.PreviousRefreshHash, after.PreviousRefreshHash)
}

// [FORK] PostgreSQL 空库路径：没有 user_sessions 时一次 AutoMigrate 就应建出 device_id 与索引。
func assertFreshUserSessionSchemaOnPostgres(t *testing.T, db *gorm.DB) {
	t.Helper()
	schema := fmt.Sprintf("device_fresh_%d", time.Now().UnixNano())
	require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() { _ = db.Exec("DROP SCHEMA " + schema + " CASCADE").Error })
	require.NoError(t, db.Exec("SET search_path TO "+schema).Error)
	require.NoError(t, db.AutoMigrate(&UserSession{}))

	var dataType string
	require.NoError(t, db.Raw(`SELECT data_type FROM information_schema.columns
		WHERE table_schema = ? AND table_name = 'user_sessions' AND column_name = 'device_id'`, schema).
		Row().Scan(&dataType))
	require.Equal(t, "character varying", dataType)

	var indexCount int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_indexes WHERE schemaname = ? AND tablename = 'user_sessions' AND indexname = 'idx_user_sessions_device_id'`, schema).Scan(&indexCount).Error)
	require.Equal(t, int64(1), indexCount)
}

// [FORK] PostgreSQL 升级路径：真实 PG 上验证旧表升级、字段/索引、存量数据与复用 SQL。
func TestUserSessionDeviceIDUpgradeOnPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN not set")
	}
	previousDB := DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		DB = previousDB
		common.SetDatabaseTypes(previousMain, previousLog)
	})

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	assertFreshUserSessionSchemaOnPostgres(t, db)

	schema := fmt.Sprintf("device_upgrade_%d", time.Now().UnixNano())
	require.NoError(t, db.Exec("CREATE SCHEMA IF NOT EXISTS "+schema).Error)
	require.NoError(t, db.Exec("SET search_path TO "+schema).Error)
	t.Cleanup(func() { _ = db.Exec("DROP SCHEMA " + schema + " CASCADE").Error })

	require.NoError(t, db.AutoMigrate(&legacyUserSession{}))
	now := time.Now().Unix()
	require.NoError(t, db.Create(&legacyUserSession{
		SID: "legacy-sid", UserID: 7, Version: 1, UserAuthVersion: 1, Status: "active",
		RefreshHash: strings.Repeat("a", 64), LoginMethod: "password", IP: "1.1.1.1",
		UserAgent: "old-agent", CreatedAt: now, LastActiveAt: now, ExpiresAt: now + 86400,
	}).Error)

	DB = db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	require.NoError(t, DB.AutoMigrate(&UserSession{}))
	require.NoError(t, DB.AutoMigrate(&UserSession{}))

	var dataType, maxLength string
	require.NoError(t, db.Raw(`SELECT data_type, character_maximum_length::text FROM information_schema.columns
		WHERE table_schema = ? AND table_name = 'user_sessions' AND column_name = 'device_id'`, schema).
		Row().Scan(&dataType, &maxLength))
	require.Equal(t, "character varying", dataType)
	require.Equal(t, "64", maxLength)

	var indexCount int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_indexes WHERE schemaname = ? AND tablename = 'user_sessions' AND indexname = 'idx_user_sessions_device_id'`, schema).Scan(&indexCount).Error)
	require.Equal(t, int64(1), indexCount)

	var legacy UserSession
	require.NoError(t, db.Where("sid = ?", "legacy-sid").First(&legacy).Error)
	require.Equal(t, int64(now), legacy.CreatedAt)
	require.Equal(t, "", legacy.DeviceID)

	require.NoError(t, db.Create(&UserSession{
		SID: "new-sid", UserID: 7, Version: 1, UserAuthVersion: 1, Status: UserSessionStatusActive,
		RefreshHash: strings.Repeat("b", 64), LoginMethod: "password", DeviceID: "dev-pg",
		CreatedAt: now, LastActiveAt: now, ExpiresAt: now + 86400,
	}).Error)
	found, err := FindReusableUserSession(7, "dev-pg", now+10)
	require.NoError(t, err)
	require.NotNil(t, found)
	require.Equal(t, "new-sid", found.SID)
	require.NoError(t, ReuseUserSession(found, "passkey", strings.Repeat("c", 64), "2.2.2.2", "new-agent", "dev-pg", now+20, now+86400))

	var after UserSession
	require.NoError(t, db.Where("sid = ?", "new-sid").First(&after).Error)
	require.Equal(t, strings.Repeat("c", 64), after.RefreshHash)
	require.Equal(t, "2.2.2.2", after.IP)
	require.Equal(t, "passkey", after.LoginMethod, "复用应记录本次登录方式")

	assertReuseRejectsStaleHash(t, db, "new-sid", now)
}

// [FORK] MySQL 空库路径：没有 user_sessions 时一次 AutoMigrate 就应建出 device_id 与索引。
func assertFreshUserSessionSchemaOnMySQL(t *testing.T, db *gorm.DB) {
	t.Helper()
	database := fmt.Sprintf("device_fresh_%d", time.Now().UnixNano())
	require.NoError(t, db.Exec("CREATE DATABASE "+database).Error)
	t.Cleanup(func() { _ = db.Exec("DROP DATABASE " + database).Error })
	require.NoError(t, db.Exec("USE "+database).Error)
	require.NoError(t, db.AutoMigrate(&UserSession{}))

	var columnType string
	require.NoError(t, db.Raw(`SELECT column_type FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = 'user_sessions' AND column_name = 'device_id'`).
		Row().Scan(&columnType))
	require.Equal(t, "varchar(64)", columnType)

	var indexCount int64
	require.NoError(t, db.Raw(`SELECT count(DISTINCT index_name) FROM information_schema.statistics
		WHERE table_schema = DATABASE() AND table_name = 'user_sessions' AND index_name = 'idx_user_sessions_device_id'`).
		Scan(&indexCount).Error)
	require.Equal(t, int64(1), indexCount)
}

// [FORK] MySQL 升级路径：真实 MySQL 上验证旧表升级、字段/索引、存量数据与复用 SQL。
func TestUserSessionDeviceIDUpgradeOnMySQL(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_MYSQL_DSN"))
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN not set")
	}
	previousDB := DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		DB = previousDB
		common.SetDatabaseTypes(previousMain, previousLog)
	})

	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	assertFreshUserSessionSchemaOnMySQL(t, db)

	database := fmt.Sprintf("device_upgrade_%d", time.Now().UnixNano())
	require.NoError(t, db.Exec("CREATE DATABASE IF NOT EXISTS "+database).Error)
	require.NoError(t, db.Exec("USE "+database).Error)
	t.Cleanup(func() { _ = db.Exec("DROP DATABASE " + database).Error })

	require.NoError(t, db.AutoMigrate(&legacyUserSession{}))
	now := time.Now().Unix()
	require.NoError(t, db.Create(&legacyUserSession{
		SID: "legacy-sid", UserID: 7, Version: 1, UserAuthVersion: 1, Status: "active",
		RefreshHash: strings.Repeat("a", 64), LoginMethod: "password", IP: "1.1.1.1",
		UserAgent: "old-agent", CreatedAt: now, LastActiveAt: now, ExpiresAt: now + 86400,
	}).Error)

	DB = db
	common.SetDatabaseTypes(common.DatabaseTypeMySQL, common.DatabaseTypeMySQL)
	require.NoError(t, DB.AutoMigrate(&UserSession{}))
	require.NoError(t, DB.AutoMigrate(&UserSession{}))

	var columnType string
	require.NoError(t, db.Raw(`SELECT column_type FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = 'user_sessions' AND column_name = 'device_id'`).
		Row().Scan(&columnType))
	require.Equal(t, "varchar(64)", columnType)

	var indexCount int64
	require.NoError(t, db.Raw(`SELECT count(DISTINCT index_name) FROM information_schema.statistics
		WHERE table_schema = DATABASE() AND table_name = 'user_sessions' AND index_name = 'idx_user_sessions_device_id'`).
		Scan(&indexCount).Error)
	require.Equal(t, int64(1), indexCount)

	var legacy UserSession
	require.NoError(t, db.Where("sid = ?", "legacy-sid").First(&legacy).Error)
	require.Equal(t, int64(now), legacy.CreatedAt)
	require.Equal(t, "", legacy.DeviceID)

	require.NoError(t, db.Create(&UserSession{
		SID: "new-sid", UserID: 7, Version: 1, UserAuthVersion: 1, Status: UserSessionStatusActive,
		RefreshHash: strings.Repeat("b", 64), LoginMethod: "password", DeviceID: "dev-mysql",
		CreatedAt: now, LastActiveAt: now, ExpiresAt: now + 86400,
	}).Error)
	found, err := FindReusableUserSession(7, "dev-mysql", now+10)
	require.NoError(t, err)
	require.NotNil(t, found)
	require.Equal(t, "new-sid", found.SID)
	require.NoError(t, ReuseUserSession(found, "passkey", strings.Repeat("c", 64), "2.2.2.2", "new-agent", "dev-mysql", now+20, now+86400))

	var after UserSession
	require.NoError(t, db.Where("sid = ?", "new-sid").First(&after).Error)
	require.Equal(t, strings.Repeat("c", 64), after.RefreshHash)
	require.Equal(t, "2.2.2.2", after.IP)
	require.Equal(t, "passkey", after.LoginMethod)

	assertReuseRejectsStaleHash(t, db, "new-sid", now)
}
