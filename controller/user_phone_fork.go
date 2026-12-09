package controller

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var phoneForkRe = regexp.MustCompile(`^[0-9]{11}$`)

// 字符集必须与 token-master2 的 btrim 逐字一致：btrim 默认只去 ASCII 空格，
// 制表符/换行/全角空格(U+3000)/NBSP(U+00A0) 都要显式列出。
const phoneForkTrimChars = " \t\r\n　 "

var ErrInvalidPhoneFork = common.NewMessage("Phone number must be 11 digits")
var ErrPhoneTakenFork = common.NewMessage("Phone number is already used by another user")
var ErrPhoneMixedFieldsFork = common.NewMessage("The phone number must be updated separately from other profile fields")
var ErrPhoneRateLimitedFork = common.NewMessage("Too many phone number change attempts, please try again later")
var ErrPhoneUpdateFailedFork = common.NewMessage("Update failed")

// normalizePhoneFork 归一手机号：建号与自助改号共用同一套规则。
// 返回 nil 表示「没有手机号」——空串与纯空白都归一成 nil，而不是空串（空串会占唯一索引）。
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
//
// excludeUserID > 0 时允许号码仍属于该用户：自助改号重复提交当前号码不应被误判成占用，
// 管理端合并编辑也用它排除目标自己那一行（建号传 0）。注意「与当前值相同」在调用点就先判了、
// 不会走到预检，所以这个参数实际只兜「库里存着未归一的旧值、与归一后的新值文本不等」这种情形。
func ensurePhoneFreeWithTx(tx *gorm.DB, phone string, excludeUserID int) error {
	query := tx.Model(&model.User{}).Unscoped().Where("phone = ?", phone)
	if excludeUserID > 0 {
		query = query.Where("id <> ?", excludeUserID)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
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
			if err := ensurePhoneFreeWithTx(tx, *phone, userId); err != nil {
				return err
			}
		}
		return tx.Model(&model.User{}).Where("id = ?", userId).Update("phone", phone).Error
	})
}

// handleSelfPhoneUpdateFork 处理 PUT /api/user/self 里携带 phone 的自助改号分支。
// 不验短信、不验归属（产品决定，2026-12-09 owner 确认）；前提是 phone 只用于展示，
// 不得作为登录、找回或 2FA 因子，一旦进入认证链路必须先补归属验证与 step-up。
// 归一与查重沿用建号规则，唯一索引兜住并发；
// UpdateWithTx 的整行覆盖显式排除 phone，所以必须在这里单独写库。
//
// 兼容整对象回填的客户端：phone 与库里当前值相同时视为回显——不写库、不审计，
// 从请求里摘掉后继续走其它字段的原有分支。只有号码真的变化（或首次设置）时才要求
// phone 单独提交，避免命中其它早退分支后号码被静默丢掉（未知字段仍按原逻辑忽略）。
//
// handled 为 true 表示响应已写出，调用方应立即 return；为 false 表示 phone 是回显且
// 与其它字段同现，phone 已从 requestData 摘除，调用方应继续处理其余字段。
//
// 处理顺序即契约：只有确认是回显才早退且不扣额度；格式非法、字段冲突与真实写库都在
// 同一处扣额度后再给出结果。调整顺序会同时改变「哪些请求消耗额度」和「审计里记什么」，
// 改动前先读 user_phone_fork_test.go 里对应的用例。
func handleSelfPhoneUpdateFork(c *gin.Context, requestData map[string]any, passwordRequested bool) (handled bool) {
	phoneValue := requestData["phone"]
	userId := c.GetInt("id")
	phoneSucceeded := false
	phoneEcho := false
	// change 描述本次提交想让号码变成什么（set/changed/cleared），失败请求同样记录，
	// 便于回溯「试过把号码改成谁」；只存掩码号码，审计里不落完整号码。
	phoneChange := ""
	phoneMasked := ""
	defer func() {
		if phoneEcho {
			return
		}
		auditParams := map[string]any{"success": phoneSucceeded}
		if phoneChange != "" {
			auditParams["change"] = phoneChange
		}
		if phoneMasked != "" {
			auditParams["phone_masked"] = phoneMasked
		}
		recordUserSecurityAudit(c, userId, "user.phone_update", auditParams)
	}()

	var phoneStr string
	isString := true
	if phoneValue != nil {
		phoneStr, isString = phoneValue.(string)
	}

	conflictField := ""
	for _, field := range []string{"username", "display_name", "password", "sidebar_modules", "language"} {
		if _, exists := requestData[field]; !exists || (field == "password" && !passwordRequested) {
			continue
		}
		conflictField = field
		break
	}

	// 回显判定必须独立于 conflictField：单独提交当前号码同样算回显，
	// 否则会白扣一次限流额度、重复写库，并写出一条没有变化的审计。
	//
	// 这次读取在写事务之外：并发两个请求可能读到旧值，从而多扣一次额度，或以后写者
	// 覆盖先写者。号码唯一性始终由 uk_users_phone 兜住，回显本身是幂等语义，因此
	// 不为此加锁，避免把一次读放大成串行事务。
	//
	// 非字符串的 phone 不可能是回显，不必读库。
	var storedPhone *string
	var err error
	if isString {
		storedPhone, err = model.GetUserPhoneFork(userId)
		if err != nil {
			logger.LogError(c, common.LogText("read phone for user failed: %v", err))
			c.Set("security_error_code", "PHONE_UPDATE_FAILED")
			common.ApiErrorStatus(c, http.StatusOK, ErrPhoneUpdateFailedFork, gin.H{"code": "PHONE_UPDATE_FAILED"})
			return true
		}
	}

	phoneInvalid := !isString
	var phone *string
	if isString && phoneValue != nil {
		// 先比对原文、再归一：库里可能存着未归一的旧值（带 "+86" 前缀、空格等），
		// 整对象回填的客户端会把原值发回来。若先做严格校验，这类用户每次保存资料都会
		// 收到 PHONE_INVALID，连手机号以外的字段也存不了。原文与库里完全一致即视为回显。
		if storedPhone != nil && phoneStr == *storedPhone {
			phone = storedPhone
		} else {
			phone, err = normalizePhoneFork(phoneStr)
			if err != nil {
				phoneInvalid = true
			}
		}
	}

	samePhone := !phoneInvalid && ((phone == nil && storedPhone == nil) ||
		(phone != nil && storedPhone != nil && *phone == *storedPhone))
	phoneEcho = samePhone

	if !phoneInvalid {
		switch {
		case phone == nil:
			phoneChange = "cleared"
		case storedPhone == nil:
			phoneChange = "set"
		default:
			phoneChange = "changed"
		}
		// 回显可能带回未归一的旧值，长度不一定是 11；只有通过正则校验的号码才做掩码。
		if phone != nil && phoneForkRe.MatchString(*phone) {
			phoneMasked = (*phone)[:3] + "****" + (*phone)[7:]
		}
	}

	if conflictField != "" && samePhone {
		// 与其它字段同现且号码未变：摘掉 phone，继续走其它字段的原有分支。
		delete(requestData, "phone")
		return false
	}
	if samePhone {
		// 单独提交当前号码：直接按回显成功返回，不进入限流与写库。
		common.ApiSuccessT(c, "Update successful", gin.H{"phone": phone})
		return true
	}

	// 走到这里已确定是一次非回显的改号尝试（含格式非法与字段冲突），先扣额度再判结果。
	// 若把非法/冲突分支放在限流之前，它们既不消耗额度、又要在 defer 里同步写审计，
	// 已登录账号即可用这类请求刷审计日志。回显在上面已返回，不消耗额度。
	if allowed, retryAfter := middleware.TakePhoneUpdateQuota(c); !allowed {
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
		}
		c.Set("security_error_code", "PHONE_RATE_LIMITED")
		common.ApiErrorStatus(c, http.StatusTooManyRequests, ErrPhoneRateLimitedFork, gin.H{"code": "PHONE_RATE_LIMITED"})
		return true
	}
	if phoneInvalid {
		c.Set("security_error_code", "PHONE_INVALID")
		common.ApiErrorStatus(c, http.StatusOK, ErrInvalidPhoneFork, gin.H{"code": "PHONE_INVALID"})
		return true
	}
	if conflictField != "" {
		c.Set("security_error_code", "PHONE_CONFLICT")
		common.ApiErrorStatus(c, http.StatusOK, ErrPhoneMixedFieldsFork, gin.H{"code": "PHONE_CONFLICT", "field": conflictField})
		return true
	}
	if err := updateSelfPhoneFork(userId, phone); err != nil {
		if errors.Is(err, ErrPhoneTakenFork) || model.IsPhoneDuplicate(err) {
			c.Set("security_error_code", "PHONE_TAKEN")
			common.ApiErrorStatus(c, http.StatusOK, ErrPhoneTakenFork, gin.H{"code": "PHONE_TAKEN"})
			return true
		}
		logger.LogError(c, common.LogText("update phone for user failed: %v", err))
		c.Set("security_error_code", "PHONE_UPDATE_FAILED")
		common.ApiErrorStatus(c, http.StatusOK, ErrPhoneUpdateFailedFork, gin.H{"code": "PHONE_UPDATE_FAILED"})
		return true
	}
	phoneSucceeded = true
	common.ApiSuccessT(c, "Update successful", gin.H{"phone": phone})
	return true
}
