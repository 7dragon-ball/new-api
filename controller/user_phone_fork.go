package controller

import (
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"gorm.io/gorm"
)

var phoneForkRe = regexp.MustCompile(`^[0-9]{11}$`)

// 字符集必须与 token-master2 的 btrim 逐字一致：btrim 默认只去 ASCII 空格，
// 制表符/换行/全角空格(U+3000)/NBSP(U+00A0) 都要显式列出。
const phoneForkTrimChars = " \t\r\n　 "

var ErrInvalidPhoneFork = common.NewMessage("Phone number must be 11 digits")
var ErrPhoneTakenFork = common.NewMessage("Phone number is already used by another user")

// normalizePhoneFork 归一建号请求里的手机号。
// 返回 nil 表示「没有手机号」——空串与纯空白都归一成 nil，不是 ”（空串会占唯一索引）。
func normalizePhoneFork(raw string) (*string, error) {
	trimmed := strings.Trim(raw, phoneForkTrimChars)
	if trimmed == "" {
		return nil, nil
	}
	if !phoneForkRe.MatchString(trimmed) {
		return nil, ErrInvalidPhoneFork
	}
	return &trimmed, nil
}

// ensurePhoneFreeWithTx 在事务内预检号码占用。调用方必须已在事务里。
//
// 真正的保证是 uk_users_phone 唯一索引：并发窗口只能由约束兜住。预检的作用只是让
// 常规的重复请求不必依赖一次注定失败的 insert，并给出可读的 PHONE_TAKEN；它被绕过时
// 唯一索引会兜住，IsPhoneDuplicate 映射成同一个错误码。
//
// Unscoped() 是必需的：索引不过滤 deleted_at，软删用户仍占着号码，预检若只看未删除行，
// 就会把「必然撞索引」的请求当成可通过。
func ensurePhoneFreeWithTx(tx *gorm.DB, phone string) error {
	var count int64
	if err := tx.Model(&model.User{}).Unscoped().Where("phone = ?", phone).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrPhoneTakenFork
	}
	return nil
}

// ensurePhoneFreeExceptUserWithTx 与 ensurePhoneFreeWithTx 同口径，但允许号码仍属于 userId 自己：
// 自助改号重复提交当前号码时不应被预检误判成占用。软删用户仍占号，所以同样 Unscoped。
func ensurePhoneFreeExceptUserWithTx(tx *gorm.DB, phone string, userId int) error {
	var count int64
	if err := tx.Model(&model.User{}).Unscoped().Where("phone = ? AND id <> ?", phone, userId).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrPhoneTakenFork
	}
	return nil
}

// updateSelfPhoneFork 写当前用户的手机号；phone=nil 表示清空。
//
// 直接写列而不是走 UpdateWithTx：那里对结构体 Updates 且显式 Omit("phone")。
// 唯一索引 uk_users_phone 是并发下的最终保证，IsPhoneDuplicate 由调用方映射成 PHONE_TAKEN。
func updateSelfPhoneFork(userId int, phone *string) error {
	return model.DB.Transaction(func(tx *gorm.DB) error {
		if phone != nil {
			if err := ensurePhoneFreeExceptUserWithTx(tx, *phone, userId); err != nil {
				return err
			}
		}
		return tx.Model(&model.User{}).Where("id = ?", userId).Update("phone", phone).Error
	})
}
