package model

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/migrations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// 前端按「缺值给 null、不是缺键」约定区分「没有手机号」与「字段没返回」。
// 加 omitempty 会让 nil 指针的整个键消失，必须拦住。
func TestUserWithoutPhoneSerializesNullNotMissingKey(t *testing.T) {
	user := &User{Id: 1, Username: "u", Phone: nil}
	payload, err := json.Marshal(user)
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(payload, &decoded))
	value, ok := decoded["phone"]
	assert.True(t, ok, "phone 键必须存在，不能因 omitempty 消失")
	assert.Nil(t, value, "phone 应为 null")
}

func TestUserPhoneRoundTrips(t *testing.T) {
	truncateTables(t)
	phone := "13800138000"
	user := &User{
		Username: "phone-holder", Password: "password123",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		Group: "default", AffCode: "phone-aff", Phone: &phone,
	}
	require.NoError(t, DB.Create(user).Error)

	got, err := GetUserById(user.Id, false)
	require.NoError(t, err)
	require.NotNil(t, got.Phone)
	assert.Equal(t, phone, *got.Phone)
}

// 多个无号码用户必须能共存。唯一索引本就把 NULL 视为互不相等，所以这条与
// `where:phone IS NOT NULL` 子句无关：去掉子句这条 test 也通过。
func TestMultipleUsersMayHaveNullPhone(t *testing.T) {
	truncateTables(t)
	for _, name := range []string{"no-phone-a", "no-phone-b", "no-phone-c"} {
		user := &User{
			Username: name, Password: "password123",
			Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
			Group: "default", AffCode: name + "-aff",
		}
		require.NoError(t, DB.Create(user).Error, "%s 无手机号必须能建", name)
	}
}

// 手机号不唯一：多个账号可共用同一号码。
func TestDuplicateNonEmptyPhoneIsAllowed(t *testing.T) {
	truncateTables(t)
	phone := "13900139000"
	require.NoError(t, DB.Create(newPhoneTestUser("dup-a", &phone)).Error)
	require.NoError(t, DB.Create(newPhoneTestUser("dup-b", &phone)).Error, "相同非空手机号必须允许共存")

	var count int64
	require.NoError(t, DB.Model(&User{}).Where("phone = ?", phone).Count(&count).Error)
	assert.EqualValues(t, 2, count, "两行都要真的落库")
}

// newPhoneTestUser 造一条可指定号码的账号。PG 用例要在隔离 schema 里重复造同类行，
// 这条构造与 TestDuplicateNonEmptyPhoneIsAllowed 共用。
func newPhoneTestUser(username string, phone *string) *User {
	return &User{
		Username: username, Password: "password123",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		Group: "default", AffCode: username + "-aff", Phone: phone,
	}
}

// countPhoneUniqueIndex 数当前 schema 里名为 uk_users_phone 的索引条数。
// 按名字查 pg_indexes 而不是 Migrator().HasIndex：tag 已删，升级后索引是否真的消失只能问库。
func countPhoneUniqueIndex(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Raw(
		`SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND indexname = 'uk_users_phone'`).
		Scan(&n).Error)
	return n
}

// Postgres 上验证两件事：空库 AutoMigrate 不再建 uk_users_phone；存量库（旧镜像建出的部分
// 唯一索引还在）跑一次内嵌 goose 迁移后索引被删掉、同号账号能落库。
//
// 只验空库是不够的：AutoMigrate 只建索引、从不删索引，去掉 tag 清不掉存量库，真正保证
// 「号码不唯一」的是那条 DROP 迁移 —— 所以这条用例走升级路径，先手建旧索引再跑迁移。
// 需要 TEST_POSTGRES_DSN；用独立 schema 隔离（要真建 users 表，goose 还要建版本表）。
func TestPhoneUniqueIndexDroppedByForkMigration(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}

	previousDB := DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		DB = previousDB
		common.SetDatabaseTypes(previousMain, previousLog)
	})

	schema := fmt.Sprintf("phone_goose_%d", time.Now().UnixNano())
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	// SET search_path 只对执行它的那条连接有效。锁成单连接，后续查询（含 goose 的）
	// 才都落在隔离 schema 里，不会把 users 与版本表建到共享测试库的 public 下。
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.Exec("CREATE SCHEMA IF NOT EXISTS "+schema).Error)
	require.NoError(t, db.Exec("SET search_path TO "+schema).Error)
	t.Cleanup(func() { db.Exec("DROP SCHEMA " + schema + " CASCADE") })

	DB = db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)

	// 空库：tag 已删，AutoMigrate 不该再建这个索引。
	require.NoError(t, db.AutoMigrate(&User{}))
	assert.EqualValues(t, 0, countPhoneUniqueIndex(t, db), "AutoMigrate 不应再建出 uk_users_phone")

	// 存量库：旧镜像的 AutoMigrate 建出的是部分唯一索引。
	require.NoError(t, db.Exec(
		`CREATE UNIQUE INDEX uk_users_phone ON users (phone) WHERE phone IS NOT NULL`).Error)
	require.EqualValues(t, 1, countPhoneUniqueIndex(t, db))

	// 升级：只跑内嵌迁移。这条索引只能由 goose 删，AutoMigrate 帮不上。
	require.NoError(t, runForkMigrations())
	assert.EqualValues(t, 0, countPhoneUniqueIndex(t, db), "goose 迁移必须删掉存量库的旧唯一索引")

	// 幂等：多节点启动各跑一次，第二次不能报错。
	require.NoError(t, runForkMigrations())

	// 多个无号码用户必须能共存。
	require.NoError(t, db.Create(newPhoneTestUser("pg-null-a", nil)).Error)
	require.NoError(t, db.Create(newPhoneTestUser("pg-null-b", nil)).Error)

	// 索引没了，同号账号必须能落库。
	phone := "13900139000"
	require.NoError(t, db.Create(newPhoneTestUser("pg-phone-a", &phone)).Error)
	require.NoError(t, db.Create(newPhoneTestUser("pg-phone-b", &phone)).Error, "相同非空手机号必须允许共存")

	// username 的唯一约束不受影响，仍须拒绝重名。
	err = db.Create(newPhoneTestUser("pg-phone-a", nil)).Error
	require.Error(t, err, "username 重复必须被拒")
}

// CI 里没有 PG（PG 用例会 SKIP），这条做离线的便宜兜底：语句必须真的在 Up 段里。
// 断言锚定整行，注释掉 `-- DROP INDEX ...` 会失败 —— 只 Contains 子串的话注释也算命中。
func TestDropPhoneUniqueIndexMigration(t *testing.T) {
	entry, err := fs.ReadFile(migrations.Postgres, "20261209120000_drop_uk_users_phone.sql")
	require.NoError(t, err, "删索引迁移必须保留在 migrations/postgres 下")

	up := strings.Split(string(entry), "-- +goose Down")[0]
	assert.Regexp(t, `(?m)^DROP INDEX IF EXISTS uk_users_phone;$`, up,
		"必须显式 DROP，且带 IF EXISTS 以便在全新库上成为空操作")
}

// 整行覆盖的写路径（UpdateWithTx）不得改动手机号。
// 它用 Updates(struct) + Omit 列表；GORM 会跳过 nil 指针但会写入非 nil 指针，
// 所以调用方拿一个带别的号码的对象回写就会把号改掉。
func TestUpdateWithTxNeverWritesPhone(t *testing.T) {
	truncateTables(t)
	original := "13600136000"
	user := &User{
		Username: "phone-update-tx", Password: "password123",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		Group: "default", AffCode: "phone-update-tx-aff", Phone: &original,
	}
	require.NoError(t, DB.Create(user).Error)

	// 模拟调用方手里有一个「号码不同」的快照。
	snapshot := *user
	other := "13700137000"
	snapshot.Phone = &other
	snapshot.Role = common.RoleAdminUser
	require.NoError(t, snapshot.UpdateWithTx(DB, false))

	stored, err := GetUserById(user.Id, false)
	require.NoError(t, err)
	require.NotNil(t, stored.Phone)
	assert.Equal(t, original, *stored.Phone, "UpdateWithTx 不得改动手机号")
	assert.Equal(t, common.RoleAdminUser, stored.Role, "其它列应照常写入，证明整行覆盖路径真的跑了")
}
