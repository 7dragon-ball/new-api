package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// UserVerificationState is an authoritative, credential-free projection for
// choosing an authentication method. Loading it never fetches credential secrets.
type UserVerificationState struct {
	UserID      int
	Status      int
	Role        int
	AuthVersion int64
	HasPassword bool
	HasTwoFA    bool
	TwoFALocked bool
	HasPasskey  bool
}

func GetUserVerificationState(userID int) (*UserVerificationState, error) {
	return getUserVerificationState(DB, userID, false)
}

func getUserVerificationState(tx *gorm.DB, userID int, forUpdate bool) (*UserVerificationState, error) {
	if userID <= 0 {
		return nil, ErrUserSessionInvalid
	}
	var state UserVerificationState
	query := tx.Model(&User{}).Select(
		"id AS user_id, status, role, auth_version, CASE WHEN password <> '' THEN 1 ELSE 0 END AS has_password, "+
			"EXISTS (?) AS has_two_fa, EXISTS (?) AS two_fa_locked, EXISTS (?) AS has_passkey",
		tx.Model(&TwoFA{}).Select("1").Where("user_id = ? AND is_enabled = ?", userID, true),
		tx.Model(&TwoFA{}).Select("1").Where("user_id = ? AND is_enabled = ? AND locked_until > ?", userID, true, time.Now()),
		tx.Model(&PasskeyCredential{}).Select("1").Where("user_id = ?", userID),
	).Where("id = ?", userID)
	if forUpdate {
		query = lockForUpdate(query)
	}
	if err := query.Take(&state).Error; err != nil {
		return nil, err
	}
	return &state, nil
}

// CreateUserSessionFromLoginFlow commits the one-time login authorization and
// the resulting session together. The user lock serializes credential changes
// and session issuance. validate runs inside the transaction and may write
// through tx. The returned reused reports that a same-device session was
// rotated instead of a new row being created.
func CreateUserSessionFromLoginFlow(token string, session *UserSession, validate func(*gorm.DB, *AuthFlow, *UserVerificationState) error) (reused bool, err error) { // [FORK] 增加 reused：同设备复用会话时轮换 refresh 且跳过上限，调用方据此决定是否吊销
	if session == nil || validate == nil {
		return false, ErrUserSessionInvalid
	}
	// [FORK] 复用候选必须在进入事务前读取。事务内重读拿到的是并发登录已提交的新
	// refresh_hash，用它做 CAS 必然成功，两个并发登录会共用同一 SID 并互相覆盖 refresh
	// 凭证；以事务外快照做 CAS 时，后提交者的 refresh_hash 条件不成立，回退新建会话。
	var reuseCandidate *UserSession
	if session.DeviceID != "" {
		reuseCandidate, err = findReusableUserSession(DB, session.UserID, session.DeviceID, time.Now().Unix())
		if err != nil {
			return false, err
		}
	}
	cacheDeadline := userSessionCacheDeadline()
	_, err = ConsumeAuthFlowWithAction(token, AuthFlowMatch{
		Purpose: AuthFlowPurposeLoginVerification, UserId: session.UserID,
	}, func(tx *gorm.DB, flow *AuthFlow) error {
		state, err := getUserVerificationState(tx, session.UserID, true)
		if err != nil {
			return err
		}
		if state.Status != common.UserStatusEnabled || state.AuthVersion != session.UserAuthVersion {
			return ErrUserSessionInactive
		}
		if err := validate(tx, flow, state); err != nil {
			return err
		}
		now := time.Now().Unix()
		// [FORK] 同设备复用：命中该设备未过期会话时只轮换凭证、跳过新建与上限检查。
		// 这里用事务外读到的快照做 CAS，不重读：CAS 失败说明该行已被并发登录轮换或吊销，
		// 回退新建会话，两条并发登录各自持有独立 SID。
		if reuseCandidate != nil && reuseCandidate.UserAuthVersion == session.UserAuthVersion {
			err := reuseUserSessionWithTx(tx, reuseCandidate, session.LoginMethod, session.RefreshHash, session.IP, session.UserAgent, session.DeviceID, session.LastActiveAt, session.ExpiresAt)
			if err == nil {
				*session = *reuseCandidate
				reused = true
				return nil
			}
			if !errors.Is(err, ErrUserSessionInactive) {
				return err
			}
		}
		var activeCount, issuanceCount int64
		if err := tx.Model(&UserSession{}).Where("user_id = ? AND status = ? AND expires_at > ?", session.UserID, UserSessionStatusActive, now).Count(&activeCount).Error; err != nil {
			return err
		}
		if activeCount >= int64(common.UserSessionActiveLimit) {
			return ErrUserSessionLimit
		}
		if err := tx.Model(&UserSession{}).Where("user_id = ? AND created_at > ?", session.UserID, now-common.UserSessionIssuanceWindowSeconds).Count(&issuanceCount).Error; err != nil {
			return err
		}
		if issuanceCount >= int64(common.UserSessionIssuanceLimit) {
			return ErrUserSessionIssuanceLimit
		}
		return createUserSessionWithTx(tx, session)
	})
	if err != nil {
		return false, err
	}
	return reused, publishCreatedUserSession(session, cacheDeadline)
}
