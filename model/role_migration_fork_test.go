package model

import (
	"path/filepath"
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
