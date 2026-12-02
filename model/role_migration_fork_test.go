package model

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func resetUsersForRoleMigration(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.Exec("DELETE FROM users").Error)
}

func createRoleMigrationUser(t *testing.T, username string, role int) User {
	t.Helper()
	user := User{
		Username:    username,
		Password:    "unused-password-hash",
		Role:        role,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
		AffCode:     username + "-aff",
	}
	require.NoError(t, DB.Create(&user).Error)
	return user
}

// [FORK] 无 1000、内置 root 为 100 → 升级为 1000。
func TestMigrateLegacyRootRoleUpgradesBuiltinRoot(t *testing.T) {
	resetUsersForRoleMigration(t)
	root := createRoleMigrationUser(t, "root", common.RoleRootUser)

	require.NoError(t, migrateLegacyRootRole())

	var after User
	require.NoError(t, DB.First(&after, root.Id).Error)
	assert.Equal(t, common.RoleSystemUser, after.Role)
}

// [FORK] 已存在 1000 用户 → no-op，内置 root 保持 100。
func TestMigrateLegacyRootRoleNoopWhenSystemUserExists(t *testing.T) {
	resetUsersForRoleMigration(t)
	createRoleMigrationUser(t, "existing-system", common.RoleSystemUser)
	root := createRoleMigrationUser(t, "root", common.RoleRootUser)

	require.NoError(t, migrateLegacyRootRole())

	var after User
	require.NoError(t, DB.First(&after, root.Id).Error)
	assert.Equal(t, common.RoleRootUser, after.Role)
}

// [FORK] 空库 → no-op，不报错也不造用户。
func TestMigrateLegacyRootRoleNoopOnEmptyDB(t *testing.T) {
	resetUsersForRoleMigration(t)

	require.NoError(t, migrateLegacyRootRole())

	var count int64
	require.NoError(t, DB.Model(&User{}).Count(&count).Error)
	assert.EqualValues(t, 0, count)
}

// [FORK] 主节点 + 全新库（users 表都还没建）→ InitDB 必须成功。
// 角色迁移排在 migrateDB() 的 AutoMigrate 之前，这里回归的是它不能在没有
// users 表时报 "no such table" 并让进程退出。其它 InitDB 用例都先置
// common.IsMasterNode=false，从没跑到这条主节点路径。
func TestInitDBMasterNodeOnFreshDatabase(t *testing.T) {
	previousIsMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousIsMaster })

	previousPath := common.SQLitePath
	common.SQLitePath = filepath.Join(t.TempDir(), "fresh-init.db")
	t.Cleanup(func() { common.SQLitePath = previousPath })

	t.Setenv("SQL_DSN", "")
	t.Setenv("LOG_SQL_DSN", "")

	previousDB := DB
	previousLogDB := LOG_DB
	t.Cleanup(func() {
		if sqlDB, err := DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		DB = previousDB
		LOG_DB = previousLogDB
	})

	require.NoError(t, InitDB())
	require.True(t, DB.Migrator().HasTable(&User{}))
}

// [FORK] 无 username='root' 时退化为取 id 最小的账号。
func TestMigrateLegacyRootRoleFallsBackToSmallestID(t *testing.T) {
	resetUsersForRoleMigration(t)
	first := createRoleMigrationUser(t, "oldest-admin", common.RoleRootUser)
	createRoleMigrationUser(t, "second-admin", common.RoleRootUser)

	require.NoError(t, migrateLegacyRootRole())

	var afterFirst User
	require.NoError(t, DB.First(&afterFirst, first.Id).Error)
	assert.Equal(t, common.RoleSystemUser, afterFirst.Role)

	var second User
	require.NoError(t, DB.Where("username = ?", "second-admin").First(&second).Error)
	assert.Equal(t, common.RoleRootUser, second.Role)
}

// [FORK] 角色迁移在 SQLite 与 PostgreSQL 上行为一致：无 1000 且内置 root 为 100
// 时升级为 1000，重复执行保持幂等。PostgreSQL 通过 TEST_POSTGRES_DSN 指向真实
// 实例，未配置时跳过；SQLite 始终运行。
//
// 不含 MySQL：本 fork 的 User.phone 带 `uniqueIndex:uk_users_phone` 且未设 size，
// MySQL 上 AutoMigrate(&User{}) 会直接报 1170（BLOB/TEXT 列无长度不能建索引），
// 即 MySQL 根本建不出 users 表，角色迁移无从执行。这是 fork 既有的 PostgreSQL-only
// 限制（与 department、phone 的 pgconn 判重同源），非本次角色改造引入。
func TestMigrateLegacyRootRoleDialects(t *testing.T) {
	originalDB := DB
	t.Cleanup(func() { DB = originalDB })

	for _, dialect := range []struct{ kind, env string }{
		{kind: "sqlite"},
		{kind: "postgres", env: "TEST_POSTGRES_DSN"},
	} {
		t.Run(dialect.kind, func(t *testing.T) {
			var dsn string
			if dialect.kind == "sqlite" {
				dsn = "local"
				previousPath := common.SQLitePath
				common.SQLitePath = filepath.Join(t.TempDir(), "role-migration.db")
				t.Cleanup(func() { common.SQLitePath = previousPath })
			} else {
				dsn = strings.TrimSpace(os.Getenv(dialect.env))
				if dsn == "" {
					t.Skip(dialect.env + " is not configured")
				}
			}
			t.Setenv("ROLE_MIGRATION_TEST_DSN", dsn)
			db, _, err := chooseDB("ROLE_MIGRATION_TEST_DSN", false)
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { _ = sqlDB.Close() })

			DB = db
			t.Cleanup(func() { _ = db.Migrator().DropTable(&User{}) })
			require.NoError(t, db.AutoMigrate(&User{}))

			root := createRoleMigrationUser(t, "root", common.RoleRootUser)
			require.NoError(t, migrateLegacyRootRole())

			var after User
			require.NoError(t, db.First(&after, root.Id).Error)
			assert.Equal(t, common.RoleSystemUser, after.Role)

			// 幂等：重复执行不再产生变更。
			require.NoError(t, migrateLegacyRootRole())
			var again User
			require.NoError(t, db.First(&again, root.Id).Error)
			assert.Equal(t, common.RoleSystemUser, again.Role)
		})
	}
}

// [FORK] 无 username='root'、且 id 最小的是普通用户时，回退只认 role=100，升级真正的内置 root。
func TestMigrateLegacyRootRoleFallbackSkipsNonRootSmallestID(t *testing.T) {
	resetUsersForRoleMigration(t)
	createRoleMigrationUser(t, "regular-user", common.RoleCommonUser)
	admin := createRoleMigrationUser(t, "renamed-admin", common.RoleRootUser)

	require.NoError(t, migrateLegacyRootRole())

	var afterAdmin User
	require.NoError(t, DB.First(&afterAdmin, admin.Id).Error)
	assert.Equal(t, common.RoleSystemUser, afterAdmin.Role)

	var regular User
	require.NoError(t, DB.Where("username = ?", "regular-user").First(&regular).Error)
	assert.Equal(t, common.RoleCommonUser, regular.Role)
}
