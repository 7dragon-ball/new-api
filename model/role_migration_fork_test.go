package model

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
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

	require.NoError(t, MigrateLegacyRootRole())

	var after User
	require.NoError(t, DB.First(&after, root.Id).Error)
	assert.Equal(t, common.RoleSystemUser, after.Role)
}

// [FORK] 已存在 1000 用户 → no-op，内置 root 保持 100。
func TestMigrateLegacyRootRoleNoopWhenSystemUserExists(t *testing.T) {
	resetUsersForRoleMigration(t)
	createRoleMigrationUser(t, "existing-system", common.RoleSystemUser)
	root := createRoleMigrationUser(t, "root", common.RoleRootUser)

	require.NoError(t, MigrateLegacyRootRole())

	var after User
	require.NoError(t, DB.First(&after, root.Id).Error)
	assert.Equal(t, common.RoleRootUser, after.Role)
}

// [FORK] 空库 → no-op，不报错也不造用户。
func TestMigrateLegacyRootRoleNoopOnEmptyDB(t *testing.T) {
	resetUsersForRoleMigration(t)

	require.NoError(t, MigrateLegacyRootRole())

	var count int64
	require.NoError(t, DB.Model(&User{}).Count(&count).Error)
	assert.EqualValues(t, 0, count)
}

// [FORK] 库中有用户、但既无 1000、也无任何可升级的 role=100（用户名也不是 root）时，
// 迁移无法自动完成：应返回 nil（仅打一条告警），既不报错也不误改任何账号角色。
func TestMigrateLegacyRootRoleNoopWhenNoUpgradableAccount(t *testing.T) {
	resetUsersForRoleMigration(t)
	member := createRoleMigrationUser(t, "member", common.RoleCommonUser)
	admin := createRoleMigrationUser(t, "renamed-admin", common.RoleAdminUser)

	require.NoError(t, MigrateLegacyRootRole())

	var afterMember User
	require.NoError(t, DB.First(&afterMember, member.Id).Error)
	assert.Equal(t, common.RoleCommonUser, afterMember.Role)

	var afterAdmin User
	require.NoError(t, DB.First(&afterAdmin, admin.Id).Error)
	assert.Equal(t, common.RoleAdminUser, afterAdmin.Role)
}

// [FORK] 主节点 + 全新库 → InitDB（含 AutoMigrate）必须成功。角色迁移已移出
// InitDB（改在 main.go InitResources() 的 common.InitRedisClient() 之后调用），
// 此处只回归全新库初始化本身不报错、users 表被建出。其它 InitDB 用例都先置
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

	require.NoError(t, MigrateLegacyRootRole())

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
			require.NoError(t, MigrateLegacyRootRole())

			var after User
			require.NoError(t, db.First(&after, root.Id).Error)
			assert.Equal(t, common.RoleSystemUser, after.Role)

			// 幂等：重复执行不再产生变更。
			require.NoError(t, MigrateLegacyRootRole())
			var again User
			require.NoError(t, db.First(&again, root.Id).Error)
			assert.Equal(t, common.RoleSystemUser, again.Role)
		})
	}
}

// [FORK] 存在名为 root 但角色不是 100 的账号（内置账号被改名、或普通用户占了 'root'）时，
// 不能就此放弃：仍要回退到 id 最小的 role=100 账号并升级为 1000，否则迁移静默失败、
// 系统中永远没有 1000（并会让 CheckSetup 误判未初始化）。
func TestMigrateLegacyRootRoleFallsBackWhenRootUsernameHasOtherRole(t *testing.T) {
	resetUsersForRoleMigration(t)
	squatter := createRoleMigrationUser(t, "root", common.RoleCommonUser)
	builtin := createRoleMigrationUser(t, "renamed-admin", common.RoleRootUser)

	require.NoError(t, MigrateLegacyRootRole())

	var afterSquatter User
	require.NoError(t, DB.First(&afterSquatter, squatter.Id).Error)
	assert.Equal(t, common.RoleCommonUser, afterSquatter.Role)

	var afterBuiltin User
	require.NoError(t, DB.First(&afterBuiltin, builtin.Id).Error)
	assert.Equal(t, common.RoleSystemUser, afterBuiltin.Role)
}

// [FORK] R2 回归：库中只有被禁用的 role=100（无「启用」的内置账号可升级）时，不得静默把它升成
// 1000。否则系统里唯一的 1000 处于禁用态，而越级规则 canManageTargetRole(myRole,1000)=myRole>1000
// 恒为 false，任何角色都无法再通过 API 启用它，只能手工 SQL。应保持 role/status 不变并 no-op。
func TestMigrateLegacyRootRoleSkipsDisabledLegacyRoot(t *testing.T) {
	resetUsersForRoleMigration(t)
	disabled := createRoleMigrationUser(t, "root", common.RoleRootUser)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", disabled.Id).Update("status", common.UserStatusDisabled).Error)

	require.NoError(t, MigrateLegacyRootRole())

	var after User
	require.NoError(t, DB.First(&after, disabled.Id).Error)
	assert.Equal(t, common.RoleRootUser, after.Role)
	assert.Equal(t, common.UserStatusDisabled, after.Status)
}

// [FORK] R2 回归：同时存在启用与禁用的 role=100 时，升级「启用」的那个，不动禁用账号。
func TestMigrateLegacyRootRolePrefersEnabledLegacyRoot(t *testing.T) {
	resetUsersForRoleMigration(t)
	disabled := createRoleMigrationUser(t, "root", common.RoleRootUser)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", disabled.Id).Update("status", common.UserStatusDisabled).Error)
	enabled := createRoleMigrationUser(t, "renamed-admin", common.RoleRootUser)

	require.NoError(t, MigrateLegacyRootRole())

	var afterEnabled User
	require.NoError(t, DB.First(&afterEnabled, enabled.Id).Error)
	assert.Equal(t, common.RoleSystemUser, afterEnabled.Role)

	var afterDisabled User
	require.NoError(t, DB.First(&afterDisabled, disabled.Id).Error)
	assert.Equal(t, common.RoleRootUser, afterDisabled.Role)
	assert.Equal(t, common.UserStatusDisabled, afterDisabled.Status)
}

// [FORK] 初始化探测认 `>= 100`：旧内置 100 与新的 1000 都算「已初始化」，
// 只有普通档位（10 及以下）或空库才算未初始化。
func TestRootUserExistsAcceptsLegacyAndSystemAdminRole(t *testing.T) {
	resetUsersForRoleMigration(t)
	createRoleMigrationUser(t, "legacy-root", common.RoleRootUser)
	assert.True(t, RootUserExists())

	resetUsersForRoleMigration(t)
	createRoleMigrationUser(t, "builtin-root", common.RoleSystemUser)
	assert.True(t, RootUserExists())

	resetUsersForRoleMigration(t)
	createRoleMigrationUser(t, "ordinary-admin", common.RoleAdminUser)
	assert.False(t, RootUserExists())
}

// [FORK] 迁移直接改库、绕过常规改角色路径，必须同时刷新 Redis 缓存：否则升级后
// 内置 admin 的 user:{id} 哈希仍带 role=100（key 不含启动 id、跨重启存活），鉴权会
// 在 TTL 过期前把它当作 100，「1000 管 100」在最典型的升级路径上静默失效。
func TestMigrateLegacyRootRoleRefreshesAuthCache(t *testing.T) {
	resetUsersForRoleMigration(t)
	_ = useUserCacheMiniRedis(t)

	root := createRoleMigrationUser(t, "root", common.RoleRootUser)
	require.NoError(t, populateUserCache(root))

	cached, err := cacheGetUserBase(root.Id)
	require.NoError(t, err)
	require.Equal(t, common.RoleRootUser, cached.Role)

	require.NoError(t, MigrateLegacyRootRole())

	var after User
	require.NoError(t, DB.First(&after, root.Id).Error)
	require.Equal(t, common.RoleSystemUser, after.Role)

	cached, err = cacheGetUserBase(root.Id)
	require.NoError(t, err)
	assert.Equal(t, common.RoleSystemUser, cached.Role)
}

// [FORK] C1 回归：迁移经 PublishUserAuthCache → writeUserCache 写 user:{id} 缓存时会用到
// common.RDB。历史上它放在 model.InitDB()（common.InitRedisClient() 之前），此时 RedisEnabled
// 已为 true 而 RDB 仍为 nil，writeUserCache 会在 common.RDB.Eval 上 nil 解引用 panic，
// 存量库升级进程直接崩溃。这里复现该场景：断言 RDB 未就绪时迁移不 panic，且数据库里的角色
// 仍被正确升级。
func TestMigrateLegacyRootRoleDoesNotPanicWhenRedisClientMissing(t *testing.T) {
	resetUsersForRoleMigration(t)

	previousEnabled := common.RedisEnabled
	previousRDB := common.RDB
	common.RedisEnabled = true
	common.RDB = nil
	t.Cleanup(func() {
		common.RedisEnabled = previousEnabled
		common.RDB = previousRDB
	})

	root := createRoleMigrationUser(t, "root", common.RoleRootUser)

	require.NotPanics(t, func() {
		require.NoError(t, MigrateLegacyRootRole())
	})

	var after User
	require.NoError(t, DB.First(&after, root.Id).Error)
	assert.Equal(t, common.RoleSystemUser, after.Role)
}

// [FORK] 无 username='root'、且 id 最小的是普通用户时，回退只认 role=100，升级真正的内置 root。
func TestMigrateLegacyRootRoleFallbackSkipsNonRootSmallestID(t *testing.T) {
	resetUsersForRoleMigration(t)
	createRoleMigrationUser(t, "regular-user", common.RoleCommonUser)
	admin := createRoleMigrationUser(t, "renamed-admin", common.RoleRootUser)

	require.NoError(t, MigrateLegacyRootRole())

	var afterAdmin User
	require.NoError(t, DB.First(&afterAdmin, admin.Id).Error)
	assert.Equal(t, common.RoleSystemUser, afterAdmin.Role)

	var regular User
	require.NoError(t, DB.Where("username = ?", "regular-user").First(&regular).Error)
	assert.Equal(t, common.RoleCommonUser, regular.Role)
}

// [FORK] R1/R2 跨库验证：R1 守卫用的 `role >= RoleAdminUser` 计数、R2 迁移的两条候选查询（限定
// `status=启用`）都必须在 SQLite 与 PostgreSQL 上行为一致——普通成员不计入守卫、禁用账号不被
// 升级、启用与禁用并存时只升级启用账号。DSN 未配置的库按仓库约定跳过（同 auth_cache_integrity_test.go）。
//
// 不含 MySQL：`User.Phone`（`*string` + `uniqueIndex:uk_users_phone`）在 MySQL 上映射为 TEXT，
// AutoMigrate 建唯一索引时报 1170（BLOB/TEXT column 'phone' used in key specification），
// 与本改动无关；仓库既有 `TestAuthCacheIntegrityDatabaseMatrix` 的 MySQL 分支同样失败。
func TestRoleFixDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "postgres":
				dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			previousDB, previousType := DB, common.MainDatabaseType()
			DB = db
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			initCol()
			t.Cleanup(func() {
				DB = previousDB
				common.SetMainDatabaseType(previousType)
				initCol()
				assert.NoError(t, sqlDB.Close())
			})
			require.NoError(t, db.AutoMigrate(&User{}))
			require.NoError(t, DB.Exec("DELETE FROM users").Error)

			// R1 守卫：计数只认管理员及以上，普通成员不计入。
			createRoleMigrationUser(t, "member", common.RoleCommonUser)
			createRoleMigrationUser(t, "admin", common.RoleAdminUser)
			var adminCount int64
			require.NoError(t, DB.Model(&User{}).Where("role >= ?", common.RoleAdminUser).Count(&adminCount).Error)
			assert.EqualValues(t, 1, adminCount)

			// R2：仅存在禁用的 role=100 → 不升级。
			require.NoError(t, DB.Exec("DELETE FROM users").Error)
			disabledOnly := createRoleMigrationUser(t, "root", common.RoleRootUser)
			require.NoError(t, DB.Model(&User{}).Where("id = ?", disabledOnly.Id).Update("status", common.UserStatusDisabled).Error)
			require.NoError(t, MigrateLegacyRootRole())
			var disabledOnlyAfter User
			require.NoError(t, DB.Where("id = ?", disabledOnly.Id).First(&disabledOnlyAfter).Error)
			assert.Equal(t, common.RoleRootUser, disabledOnlyAfter.Role)
			assert.Equal(t, common.UserStatusDisabled, disabledOnlyAfter.Status)

			// R2：启用 + 禁用并存 → 只升级启用账号，不动禁用账号。
			require.NoError(t, DB.Exec("DELETE FROM users").Error)
			disabled := createRoleMigrationUser(t, "root", common.RoleRootUser)
			require.NoError(t, DB.Model(&User{}).Where("id = ?", disabled.Id).Update("status", common.UserStatusDisabled).Error)
			enabled := createRoleMigrationUser(t, "renamed-admin", common.RoleRootUser)
			require.NoError(t, MigrateLegacyRootRole())
			var enabledAfter User
			require.NoError(t, DB.Where("id = ?", enabled.Id).First(&enabledAfter).Error)
			assert.Equal(t, common.RoleSystemUser, enabledAfter.Role)
			var disabledAfter User
			require.NoError(t, DB.Where("id = ?", disabled.Id).First(&disabledAfter).Error)
			assert.Equal(t, common.RoleRootUser, disabledAfter.Role)
			assert.Equal(t, common.UserStatusDisabled, disabledAfter.Status)
		})
	}
}
