package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// [FORK] 存量库角色迁移：把内置 admin 从 role=100（超级管理员）升级为
// role=1000（系统管理员）。四档改造后「1000 管 100」这条越级规则依赖系统中
// 存在一个 1000 账号；而内置 admin 只在首装时经 controller/setup.go 的
// PostSetup 创建（上游遗留的 model/main.go 的 createRootAccountIfNeed 已确认无
// 调用点并被删除），存量库（已有用户）永远不会自动得到 1000，需要此处补一次迁移。
//
// 幂等：只要已经存在任何 1000 用户即直接跳过；只升级那一个内置账号，
// 不会把所有 100 批量改成 1000。
//
// 调用点：main.go 的 InitResources() 内、common.InitRedisClient() 之后（master-only）。
// 迁移会经 PublishUserAuthCache 重发 user:{id} 缓存，必须等 common.RDB 就绪后再跑——
// 放在 InitRedisClient 之前会因 RedisEnabled=true 而 RDB=nil 触发 nil 解引用 panic。
func MigrateLegacyRootRole() error {
	// [FORK] 表存在性守卫（安全网）：users 表不存在即无存量账号可迁移，直接 no-op。
	// 正常调用路径上 migrateDB() 的 AutoMigrate 已建好该表，本守卫不会触发。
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

	// 定位内置 root：优先「username='root' 且仍是旧内置角色 100」，否则退化为 id 最小的
	// role=100 账号。存量库可能已有多个 100（旧版允许多 root），按 id 升序取到的是首装时
	// 创建的那个。
	//
	// 两条查询都限定 status=启用：升级一个被禁用的账号会让系统里唯一的 1000 处于禁用态，
	// 而越级规则 canManageTargetRole(myRole,1000)=myRole>1000 恒为 false，任何角色（含另一个
	// 1000）都无法再通过 API 把它启用，只能手工 SQL。宁可挑不出候选、告警指向人工升级，
	// 也不静默升级一个禁用账号。
	//
	// 这里必须把 role=100 写进第一条查询：若存在同名 'root' 但角色不是 100 的账号（内置账号
	// 被改过名、或普通用户占了 'root'），不能就此放弃——仍要回退到 role=100 的账号，否则
	// 迁移会静默失败、系统中永远没有 1000。
	var root User
	err := DB.Where("username = ? AND role = ? AND status = ?", "root", common.RoleRootUser, common.UserStatusEnabled).Order("id").First(&root).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = DB.Where("role = ? AND status = ?", common.RoleRootUser, common.UserStatusEnabled).Order("id").First(&root).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// [FORK] 库中挑不出「启用」的内置账号可升级：既无 username='root'（且 role=100 且启用）、
		// 也无任何启用中的 role=100。空库（无任何用户）属正常初装，静默 no-op；但若已有用户，
		// 说明 1000 与启用态 100 都已缺失（1000 是唯一内置档、无人可创建），迁移无法自动完成，
		// 告警并指向人工处理入口，避免静默失败。仅 master 节点会跑到这里。
		var total int64
		if countErr := DB.Model(&User{}).Count(&total).Error; countErr != nil {
			return countErr
		}
		if total > 0 {
			// 细分「有 role=100 但全部禁用」这种更易被误判为无关的情形：明确告警不能靠迁移
			// 自动挑一个禁用账号升级，需人工干预。
			var disabledLegacyRoots int64
			if countErr := DB.Model(&User{}).Where("role = ? AND status <> ?", common.RoleRootUser, common.UserStatusEnabled).Count(&disabledLegacyRoots).Error; countErr != nil {
				return countErr
			}
			if disabledLegacyRoots > 0 {
				common.SysLog(common.LogText("role migration: %d disabled role=100 user(s) exist and no enabled legacy root is upgradable; refusing to promote a disabled account, see fork/README.md 「十六」 for a manual upgrade", disabledLegacyRoots))
			} else {
				common.SysLog(common.LogText("role migration: no system admin (1000) and no upgradable role=100 user among %d existing users, cannot auto-upgrade; see fork/README.md 「十六」 for a manual upgrade", total))
			}
		}
		return nil
	}
	if err != nil {
		return err
	}

	if err := DB.Model(&User{}).Where("id = ?", root.Id).Update("role", common.RoleSystemUser).Error; err != nil {
		return err
	}
	// [FORK] 直接改库绕过了常规改角色路径的缓存刷新；user:{id} 哈希跨重启存活
	// （key 不含启动 id、schema 版本未变），必须显式重发，否则内置 admin 在 TTL
	// 过期前仍会被鉴权当作 role=100，「1000 管 100」在最典型的升级路径上静默失效。
	if err := PublishUserAuthCache(root.Id); err != nil {
		common.SysLog(common.LogText("publish auth cache after role migration: %s", err.Error()))
	}
	common.SysLog(common.LogText("upgraded built-in root user %d from role 100 to 1000", root.Id))
	return nil
}
