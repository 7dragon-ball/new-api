package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// [FORK] 存量库角色迁移：把内置 admin 从 role=100（超级管理员）升级为
// role=1000（系统管理员）。四档改造后「1000 管 100」这条越级规则依赖系统中
// 存在一个 1000 账号；而内置 admin 只在首装时经 controller/setup.go 的
// PostSetup 创建（model/main.go 的 createRootAccountIfNeed 已无调用点），
// 存量库（已有用户）永远不会自动得到 1000，需要此处补一次迁移。
//
// 幂等：只要已经存在任何 1000 用户即直接跳过；只升级那一个内置账号，
// 不会把所有 100 批量改成 1000。
func migrateLegacyRootRole() error {
	// [FORK] 本迁移在 migrateDB() 的 AutoMigrate 之前执行，全新库上 users 表还不存在，
	// 直接查询会报 "no such table: users" 并让 InitDB 返回错误、进程 FatalLog 退出。
	// 表不存在即没有存量账号可迁移，直接 no-op（与 ensureUserQuotaColumns 的 HasTable 守卫同口径）。
	if !DB.Migrator().HasTable(&User{}) {
		return nil
	}
	var systemUserCount int64
	if err := DB.Model(&User{}).Where("role = ?", common.RoleSystemUser).Count(&systemUserCount).Error; err != nil {
		return err
	}
	if systemUserCount > 0 {
		return nil
	}

	// 定位内置 root：优先 username='root'，找不到则退化为 id 最小的旧内置角色 100 账号。
	// 存量库可能已有多个 100（旧版允许多 root），按 id 升序取到的是首装时创建的那个。
	var root User
	err := DB.Where("username = ?", "root").Order("id").First(&root).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 没有 username='root' 时退化为取 id 最小、且仍是旧内置角色 100 的账号；
		// 若连一条记录都没有，下面对第二次查询的错误再判断，仍按 no-op 处理。
		err = DB.Where("role = ?", common.RoleRootUser).Order("id").First(&root).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}

	// 仅当该账号仍是旧的内置角色 100 时才升级。库中既无 1000、也没有任何 100
	// （如角色被逐个改过）时无法自动迁移：1000 是唯一内置档、无人可创建
	// （CreateUser 要求新角色 < 操作者角色），一旦缺失就再难恢复，
	// 故显式告警并指向人工处理入口。仅 master 节点会跑到这里。
	if root.Role != common.RoleRootUser {
		common.SysLog(common.LogText("role migration: user %d (username=%q) role=%d and no system admin (1000) exists, cannot auto-upgrade; see fork/README.md 「十六」 for a manual upgrade", root.Id, root.Username, root.Role))
		return nil
	}
	if err := DB.Model(&User{}).Where("id = ?", root.Id).Update("role", common.RoleSystemUser).Error; err != nil {
		return err
	}
	common.SysLog(common.LogText("upgraded built-in root user %d from role 100 to 1000", root.Id))
	return nil
}
