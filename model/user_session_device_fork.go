package model

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// [FORK] 同用户同设备登录复用。
//
// 上游原生没有「设备」概念，每次登录成功都 INSERT 一条 user_sessions，只有点
// 退出或 30 天到期才释放，默认单用户活跃上限 50 条；同一浏览器反复登录几十次
// 就会把上限占满、后续登录直接 409。BFF 通过 device_id（tm_device cookie）
// 标识浏览器，这里按 device 查回仍在有效期内的会话，命中就复用旧行、只轮换
// refresh 凭证并滑动有效期，不再新增行，也不占用活跃配额。
//
// 未加联合唯一索引：new-api 同时支持 SQLite/MySQL/PostgreSQL，部分唯一索引
// 不可移植；两个同设备登录并发到达的极端情况仍可能各插一条，由服务端
// USER_SESSION_ACTIVE_LIMIT 兜底。

// FindReusableUserSession 查找该设备仍在有效期内的活跃会话，没有时返回 nil, nil。
func FindReusableUserSession(userID int, deviceID string, now int64) (*UserSession, error) {
	return findReusableUserSession(DB, userID, deviceID, now)
}

func findReusableUserSessionWithTx(tx *gorm.DB, userID int, deviceID string, now int64) (*UserSession, error) {
	if tx == nil {
		tx = DB
	}
	return findReusableUserSession(tx, userID, deviceID, now)
}

func findReusableUserSession(db *gorm.DB, userID int, deviceID string, now int64) (*UserSession, error) {
	if db == nil || userID <= 0 || deviceID == "" {
		return nil, nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	var session UserSession
	err := db.Where(
		"user_id = ? AND device_id = ? AND status = ? AND revoked_at = 0 AND expires_at > ?",
		userID, deviceID, UserSessionStatusActive, now,
	).Order("created_at DESC").First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &session, nil
}

// ReuseUserSession 复用会话：轮换 refresh 凭证、滑动有效期、记录本次登录方式并刷新缓存快照。
func ReuseUserSession(session *UserSession, loginMethod, refreshHash, ip, userAgent, deviceID string, lastActiveAt, expiresAt int64) error {
	if err := reuseUserSessionWithTx(DB, session, loginMethod, refreshHash, ip, userAgent, deviceID, lastActiveAt, expiresAt); err != nil {
		return err
	}
	return publishCreatedUserSession(session, userSessionCacheDeadline())
}

// reuseUserSessionWithTx 只写库；缓存由事务提交后的 publishCreatedUserSession 统一刷新。
//
// [FORK] 轮换用 CAS，同时清空 previous_refresh_hash/previous_valid_until：
// 复用与旧会话共用同一行，若把旧凭据保留为 previous 并给宽限期，旧凭据在宽限期外重放会被
// RotateUserSessionRefresh 判定为重放并吊销整行，连带登出刚登录成功的会话。清空后旧凭据
// 只会得到 ErrUserSessionRefreshInvalid，不会触发整个 family 吊销。
//
// CAS 冲突说明该行已被另一个并发登录或刷新轮换/吊销，这里不再二次轮换，返回
// ErrUserSessionInactive 由调用方回退新建会话，两个并发登录各自持有独立 SID。
func reuseUserSessionWithTx(tx *gorm.DB, session *UserSession, loginMethod, refreshHash, ip, userAgent, deviceID string, lastActiveAt, expiresAt int64) error {
	if session == nil || session.SID == "" || refreshHash == "" || lastActiveAt <= 0 || expiresAt <= lastActiveAt {
		return ErrUserSessionInvalid
	}
	loginMethod = strings.TrimSpace(loginMethod)
	if loginMethod == "" {
		loginMethod = "unknown"
	}
	presentedHash := session.RefreshHash
	res := tx.Model(&UserSession{}).
		Where("sid = ? AND status = ? AND revoked_at = 0 AND expires_at > ? AND refresh_hash = ?",
			session.SID, UserSessionStatusActive, lastActiveAt, presentedHash).
		Updates(map[string]any{
			"device_id":             deviceID,
			"refresh_hash":          refreshHash,
			"previous_refresh_hash": "",
			"previous_valid_until":  0,
			"login_method":          loginMethod,
			"ip":                    ip,
			"user_agent":            userAgent,
			"last_active_at":        lastActiveAt,
			"expires_at":            expiresAt,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrUserSessionInactive
	}
	session.DeviceID = deviceID
	session.RefreshHash = refreshHash
	session.PreviousRefreshHash = ""
	session.PreviousValidUntil = 0
	session.LoginMethod = loginMethod
	session.IP = ip
	session.UserAgent = userAgent
	session.LastActiveAt = lastActiveAt
	session.ExpiresAt = expiresAt
	return nil
}
