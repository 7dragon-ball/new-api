package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// [FORK] 存量库角色迁移：把内置 admin 从 role=100（超级管理员）升级为
// role=1000（系统管理员）。四档改造后「1000 管 100」这条越级规则依赖系统中
// 存在一个 1000 账号；而内置 admin 只在空库时由 createRootAccountIfNeed 创建，
// 存量库（已有用户）永远不会自动得到 1000，需要此处补一次迁移。
//
// 幂等：只要已经存在任何 1000 用户即直接跳过；只升级那一个内置账号，
// 不会把所有 100 批量改成 1000。
func migrateLegacyRootRole() error {
	var systemUserCount int64
	if err := DB.Model(&User{}).Where("role = ?", common.RoleSystemUser).Count(&systemUserCount).Error; err != nil {
		return err
	}
	if systemUserCount > 0 {
		return nil
	}

	// 定位内置 root：优先 username='root'，找不到则退化为 id 最小的账号。
	var root User
	err := DB.Where("username = ?", "root").Order("id").First(&root).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 空库时这里同样返回 ErrRecordNotFound，一并当作 no-op。
		err = DB.Order("id").First(&root).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}

	// 仅当该账号仍是旧的内置角色 100 时才升级。
	if root.Role != common.RoleRootUser {
		return nil
	}
	if err := DB.Model(&User{}).Where("id = ?", root.Id).Update("role", common.RoleSystemUser).Error; err != nil {
		return err
	}
	common.SysLog(common.LogText("upgraded built-in root user %d from role 100 to 1000", root.Id))
	return nil
}
