package controller

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type createUserResult struct {
	Status  int    `json:"-"`
	Success bool   `json:"success"`
	Message string `json:"message"`
	Code    string `json:"code"`
	Data    struct {
		Id float64 `json:"id"`
	} `json:"data"`
}

// setupPhoneForkTest 在公共夹具上复位改号限流桶：限流状态是进程内的，同一用户 ID
// 在多个用例间复用，不复位会让后面的用例一开始就接近上限。放在 fork 测试文件里，
// 避免改动上游 security_enrollment_test.go 的 fixture。
func setupPhoneForkTest(t *testing.T) (*model.User, service.AuthIdentity) {
	t.Helper()
	user, identity := setupSecurityEnrollmentTest(t)
	middleware.ResetPhoneUpdateRateLimitForTest()
	return user, identity
}

// createUserOnce 发一次建号请求。**不调用夹具** —— setupUserSearchControllerTest
// 每次都换一个新的 sqlite 库，所以夹具必须在每个用例开头只调一次，之后连发多个请求。
func createUserOnce(t *testing.T, identity service.AuthIdentity, body string) createUserResult {
	t.Helper()
	response := adminUserRequest(http.MethodPost, "/api/user/", body,
		"", identity, common.RoleRootUser, nil, CreateUser)
	var result createUserResult
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	result.Status = response.Code
	return result
}

// createBody 用 common.Marshal 拼 body：手机号用例要传真实的换行/制表符，
// 手工拼串会把它们写成非法 JSON（字面换行不能出现在 JSON 字符串里）。
func createBody(username, phone string) string {
	payload := map[string]any{
		"username": username,
		"password": "password-123",
		"role":     1,
		"phone":    phone,
	}
	encoded, err := common.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func countUsers(t *testing.T) int64 {
	t.Helper()
	var n int64
	require.NoError(t, model.DB.Model(&model.User{}).Count(&n).Error)
	return n
}

func TestCreateUserStoresElevenDigitPhone(t *testing.T) {
	_, identity := setupUserSearchControllerTest(t)
	result := createUserOnce(t, identity, createBody("phone-ok", "13956026852"))
	require.True(t, result.Success, "message=%s", result.Message)

	stored, err := model.GetUserById(int(result.Data.Id), false)
	require.NoError(t, err)
	require.NotNil(t, stored.Phone)
	assert.Equal(t, "13956026852", *stored.Phone)
}

// trim 后是 11 位就放行：BFF 与前端都会 trim，上游不能因为客户端没 trim 就拒绝。
func TestCreateUserTrimsPhoneBeforeValidation(t *testing.T) {
	_, identity := setupUserSearchControllerTest(t)
	result := createUserOnce(t, identity, createBody("phone-trim", "  13956026852\n"))
	require.True(t, result.Success, "message=%s", result.Message)

	stored, err := model.GetUserById(int(result.Data.Id), false)
	require.NoError(t, err)
	require.NotNil(t, stored.Phone)
	assert.Equal(t, "13956026852", *stored.Phone)
}

func TestCreateUserRejectsNonElevenDigitPhoneWithoutInsertingRow(t *testing.T) {
	for _, phone := range []string{"1234567890", "123456789012", "abc", "138-0013-8000", "１３９５６０２６８５２"} {
		t.Run(phone, func(t *testing.T) {
			_, identity := setupUserSearchControllerTest(t)
			before := countUsers(t)
			result := createUserOnce(t, identity, createBody("phone-bad", phone))
			assert.False(t, result.Success, "%s 应被拒", phone)
			assert.Equal(t, http.StatusOK, result.Status, "业务失败沿用 HTTP 200 + success:false")
			assert.Equal(t, "PHONE_INVALID", result.Code)
			assert.EqualValues(t, before, countUsers(t), "被拒时 users 表不得新增行")
		})
	}
}

func TestCreateUserRejectsDuplicatePhoneWithoutInsertingRow(t *testing.T) {
	_, identity := setupUserSearchControllerTest(t)
	first := createUserOnce(t, identity, createBody("phone-first", "13800138000"))
	require.True(t, first.Success, "message=%s", first.Message)

	before := countUsers(t)
	second := createUserOnce(t, identity, createBody("phone-second", "13800138000"))
	assert.False(t, second.Success)
	assert.Equal(t, http.StatusOK, second.Status, "业务失败沿用 HTTP 200 + success:false")
	assert.Equal(t, "PHONE_TAKEN", second.Code)
	assert.EqualValues(t, before, countUsers(t), "号码冲突时不得新增行")
}

// 软删用户仍占着号码：唯一索引不过滤 deleted_at，与旧 user_profile_phone_key 一致。
// 这条也钉住「不得给索引加 deleted_at 过滤」这个产品口径。
func TestSoftDeletedUserStillOccupiesPhone(t *testing.T) {
	_, identity := setupUserSearchControllerTest(t)
	first := createUserOnce(t, identity, createBody("phone-deleted", "13700137001"))
	require.True(t, first.Success, "message=%s", first.Message)
	require.NoError(t, model.DB.Delete(&model.User{}, int(first.Data.Id)).Error)

	before := countUsers(t)
	second := createUserOnce(t, identity, createBody("phone-reuse", "13700137001"))
	assert.False(t, second.Success, "软删用户的号码不得被重新占用")
	assert.Equal(t, "PHONE_TAKEN", second.Code)
	assert.EqualValues(t, before, countUsers(t), "号码冲突时不得新增行")
}

// 自助注册、种子脚本都不带 phone：必须照常成功，号码为 NULL。
func TestCreateUserWithoutPhoneSucceeds(t *testing.T) {
	_, identity := setupUserSearchControllerTest(t)
	result := createUserOnce(t, identity, `{"username":"phone-none","password":"password-123","role":1}`)
	require.True(t, result.Success, "message=%s", result.Message)

	stored, err := model.GetUserById(int(result.Data.Id), false)
	require.NoError(t, err)
	assert.Nil(t, stored.Phone)
}

// 空串与纯空白等价于「没有手机号」，不能落成 ”（会占掉唯一索引）。
func TestCreateUserTreatsBlankPhoneAsNull(t *testing.T) {
	_, identity := setupUserSearchControllerTest(t)
	for i, phone := range []string{"", "   ", "\t\n"} {
		result := createUserOnce(t, identity, createBody("phone-blank"+strconv.Itoa(i), phone))
		require.True(t, result.Success, "phone=%q message=%s", phone, result.Message)
		stored, err := model.GetUserById(int(result.Data.Id), false)
		require.NoError(t, err)
		assert.Nil(t, stored.Phone, "phone=%q 应落 NULL", phone)
	}
}

// 部门校验失败必须仍然优先于手机号写入，且不新增行（回归：新增的预检不能改变既有事务语义）。
func TestCreateUserUnknownDepartmentStillRejectsBeforePhone(t *testing.T) {
	_, identity := setupUserSearchControllerTest(t)
	before := countUsers(t)
	result := createUserOnce(t, identity,
		`{"username":"phone-ghost-dept","password":"password-123","role":1,"department_id":999999,"phone":"13700137000"}`)
	assert.False(t, result.Success)
	assert.Equal(t, "Department not found", result.Message)
	assert.EqualValues(t, before, countUsers(t), "部门被拒时不得新增行")
}

func TestNormalizePhoneFork(t *testing.T) {
	for _, raw := range []string{"", "   ", "\t\n", "　"} {
		got, err := normalizePhoneFork(raw)
		require.NoError(t, err, "raw=%q", raw)
		assert.Nil(t, got, "raw=%q 应归一为 nil", raw)
	}
	got, err := normalizePhoneFork(" 13956026852 ")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "13956026852", *got)

	for _, raw := range []string{"1234567890", "123456789012", "abc", "１３９５６０２６８５２"} {
		_, err := normalizePhoneFork(raw)
		assert.ErrorIs(t, err, ErrInvalidPhoneFork, "raw=%q 应报格式错误", raw)
	}
}

// 编辑路径可改 phone：带 department_id 的 PUT /api/user/ 走 fork 的合并编辑，
// body 里出现的 phone 必须落库（键不存在时才完全不动）。
func TestEditingUserChangesPhone(t *testing.T) {
	_, identity := setupUserSearchControllerTest(t)
	created := createUserOnce(t, identity, createBody("phone-editable", "13600136000"))
	require.True(t, created.Success, "message=%s", created.Message)
	userId := int(created.Data.Id)

	dept := &model.Department{Name: "手机号可改"}
	require.NoError(t, model.DB.Save(dept).Error)

	body := `{"id":` + strconv.Itoa(userId) + `,"department_id":` +
		strconv.Itoa(dept.Id) + `,"phone":"13500135000"}`
	response := adminUserRequest(http.MethodPut, "/api/user/", body, "",
		identity, common.RoleRootUser, nil, UpdateUser)
	var result struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, "message=%s", result.Message)

	stored, err := model.GetUserById(userId, false)
	require.NoError(t, err)
	require.NotNil(t, stored.Phone)
	assert.Equal(t, "13500135000", *stored.Phone, "编辑应写入新手机号")
	require.NotNil(t, stored.DepartmentId, "部门应已生效，证明走的是合并编辑路径")
	assert.Equal(t, dept.Id, *stored.DepartmentId)
}

// 自助换号：体里只带 phone，不要求 proof（产品决定不验短信/归属）。
func TestUpdateSelfChangesPhone(t *testing.T) {
	user, identity := setupPhoneForkTest(t)
	response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
		`{"phone":"13956026852"}`, "", identity, UpdateSelf)
	var result struct {
		Success bool `json:"success"`
		Data    struct {
			Phone *string `json:"phone"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	require.NotNil(t, result.Data.Phone)
	assert.Equal(t, "13956026852", *result.Data.Phone)

	stored, err := model.GetUserById(user.Id, false)
	require.NoError(t, err)
	require.NotNil(t, stored.Phone)
	assert.Equal(t, "13956026852", *stored.Phone)

	// 审计要能区分「设置」并给出掩码号码，排查时不必回读 users.phone。
	var auditLog model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ? AND user_id = ?", "user.phone_update", user.Id).
		Order("created_at DESC").First(&auditLog).Error)
	params := auditParamsOf(t, auditLog)
	assert.Equal(t, "set", params["change"])
	assert.Equal(t, "139****6852", params["phone_masked"])
	assert.NotContains(t, params, "phone", "审计里不得出现完整号码")
}

// 重复提交当前号码是回显：不写库、不审计，也不消耗限流额度。
func TestUpdateSelfKeepsSamePhone(t *testing.T) {
	user, identity := setupPhoneForkTest(t)
	phone := "13956026852"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("phone", phone).Error)

	// 额度是 5 次/10 分钟；若回显被当成改号，第 6 次就会出现 429。
	for i := range 6 {
		response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
			`{"phone":"13956026852"}`, "", identity, UpdateSelf)
		require.Equal(t, http.StatusOK, response.Code, "第 %d 次: %s", i+1, response.Body.String())
		var result struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		assert.True(t, result.Success, "第 %d 次: %s", i+1, response.Body.String())
	}

	stored, err := model.GetUserById(user.Id, false)
	require.NoError(t, err)
	require.NotNil(t, stored.Phone)
	assert.Equal(t, phone, *stored.Phone)

	var auditCount int64
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).
		Where("action = ?", "user.phone_update").Count(&auditCount).Error)
	assert.Zero(t, auditCount, "回显不得写审计")
}

// 未归一的旧值（历史数据）：原样回填也必须视为回显，不能因先做严格校验而让整对象保存失败。
func TestUpdateSelfEchoesUnnormalizedStoredPhone(t *testing.T) {
	user, identity := setupPhoneForkTest(t)
	stored := "+8613956026852"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("phone", stored).Error)

	// 与其它字段同现：应摘掉 phone 后继续，language 正常更新且不返回 PHONE_CONFLICT。
	response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
		`{"phone":"+8613956026852","language":"en"}`, "", identity, UpdateSelf)
	require.Equal(t, http.StatusOK, response.Code)
	var result struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.True(t, result.Success, response.Body.String())

	after, err := model.GetUserById(user.Id, false)
	require.NoError(t, err)
	require.NotNil(t, after.Phone)
	assert.Equal(t, stored, *after.Phone, "回显不得改写未归一的旧值")

	var auditCount int64
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).
		Where("action = ?", "user.phone_update").Count(&auditCount).Error)
	assert.Zero(t, auditCount, "回显不得写审计")
}

// 个人中心回显：GetSelf 必须带上手机号，这是写路径之外的另一半需求。
func TestGetSelfReturnsPhone(t *testing.T) {
	user, identity := setupPhoneForkTest(t)
	phone := "13956026852"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("phone", phone).Error)

	response := securityEnrollmentRequest(http.MethodGet, "/api/user/self", "", "", identity, GetSelf)
	var result struct {
		Success bool `json:"success"`
		Data    struct {
			Phone *string `json:"phone"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())
	require.NotNil(t, result.Data.Phone)
	assert.Equal(t, phone, *result.Data.Phone)
}

// 格式错误：业务失败沿用 HTTP 200 + success:false，号码保持原值。
func TestUpdateSelfRejectsInvalidPhone(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"ten_digits", `{"phone":"1234567890"}`},
		{"number_type", `{"phone":12345678901}`},
		{"bool_type", `{"phone":true}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user, identity := setupPhoneForkTest(t)
			response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
				tc.body, "", identity, UpdateSelf)
			var result struct {
				Success bool   `json:"success"`
				Code    string `json:"code"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.False(t, result.Success)
			assert.Equal(t, http.StatusOK, response.Code)
			assert.Equal(t, "PHONE_INVALID", result.Code)

			stored, err := model.GetUserById(user.Id, false)
			require.NoError(t, err)
			assert.Nil(t, stored.Phone)
		})
	}

	// 非法请求也是一次真实的改号尝试：与改号共用额度，不能成为刷审计的免费通道。
	t.Run("consumes_quota", func(t *testing.T) {
		_, identity := setupPhoneForkTest(t)
		for i := range 5 {
			response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
				`{"phone":"1234567890"}`, "", identity, UpdateSelf)
			require.Equal(t, http.StatusOK, response.Code, "第 %d 次: %s", i+1, response.Body.String())
			var result struct {
				Code string `json:"code"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, "PHONE_INVALID", result.Code, "第 %d 次: %s", i+1, response.Body.String())
		}

		response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
			`{"phone":"1234567890"}`, "", identity, UpdateSelf)
		var result struct {
			Code string `json:"code"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		assert.Equal(t, http.StatusTooManyRequests, response.Code)
		assert.Equal(t, "PHONE_RATE_LIMITED", result.Code)
	})
}

// 号码已被他人占用时拒绝，且不改动自身号码（软删用户占用号码由建号路径的
// TestSoftDeletedUserStillOccupiesPhone 覆盖）。
func TestUpdateSelfRejectsTakenPhone(t *testing.T) {
	user, identity := setupPhoneForkTest(t)
	other := &model.User{
		Username: "phone-owner", Password: "password-123", DisplayName: "Phone Owner",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "phone-owner",
		Phone: func() *string { p := "13800138000"; return &p }(),
	}
	require.NoError(t, model.DB.Create(other).Error)

	response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
		`{"phone":"13800138000"}`, "", identity, UpdateSelf)
	var result struct {
		Success bool   `json:"success"`
		Code    string `json:"code"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.False(t, result.Success)
	assert.Equal(t, http.StatusOK, response.Code)
	assert.Equal(t, "PHONE_TAKEN", result.Code)

	stored, err := model.GetUserById(user.Id, false)
	require.NoError(t, err)
	assert.Nil(t, stored.Phone)

	// 失败也要留审计：success=false、沿用 HTTP 200，便于回溯撞号尝试。
	var failedAudit model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ? AND user_id = ?", "user.phone_update", user.Id).
		Order("created_at DESC").First(&failedAudit).Error)
	assert.False(t, failedAudit.Success)
	assert.Equal(t, http.StatusOK, failedAudit.Status)
	failedParams := auditParamsOf(t, failedAudit)
	assert.Equal(t, "set", failedParams["change"], "失败也要记录请求的目标动作")
	assert.Equal(t, "138****8000", failedParams["phone_masked"])
}

// 空串等价于解绑：落 NULL，不占唯一索引。
func TestUpdateSelfClearsPhoneWithBlank(t *testing.T) {
	user, identity := setupPhoneForkTest(t)
	phone := "13956026852"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("phone", phone).Error)

	response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
		`{"phone":"  "}`, "", identity, UpdateSelf)
	var result struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())

	stored, err := model.GetUserById(user.Id, false)
	require.NoError(t, err)
	assert.Nil(t, stored.Phone)

	var auditLog model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ? AND user_id = ?", "user.phone_update", user.Id).
		Order("created_at DESC").First(&auditLog).Error)
	params := auditParamsOf(t, auditLog)
	assert.Equal(t, "cleared", params["change"])
	assert.NotContains(t, params, "phone_masked", "解绑没有新号码可记")
}

// JSON null 与空串等价：解绑并落 NULL。
func TestUpdateSelfClearsPhoneWithNull(t *testing.T) {
	user, identity := setupPhoneForkTest(t)
	phone := "13956026852"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("phone", phone).Error)

	response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
		`{"phone":null}`, "", identity, UpdateSelf)
	var result struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())

	stored, err := model.GetUserById(user.Id, false)
	require.NoError(t, err)
	assert.Nil(t, stored.Phone)
}

// phone 必须单独提交：与其它资料字段同现时报错，而不是命中早退分支后把 phone 静默丢掉。
func TestUpdateSelfRejectsMixedPhoneFields(t *testing.T) {
	cases := []struct {
		name  string
		field string
		body  string
	}{
		{"display_name", "display_name", `{"phone":"13956026852","display_name":"新名字"}`},
		{"username", "username", `{"phone":"13956026852","username":"rename-me"}`},
		{"password", "password", `{"phone":"13956026852","password":"new-password-123"}`},
		{"sidebar_modules", "sidebar_modules", `{"phone":"13956026852","sidebar_modules":"{}"}`},
		{"language", "language", `{"phone":"13956026852","language":"en"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user, identity := setupPhoneForkTest(t)
			originalUsername, originalDisplayName := user.Username, user.DisplayName

			response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
				tc.body, "", identity, UpdateSelf)
			var result struct {
				Success bool   `json:"success"`
				Code    string `json:"code"`
				Field   string `json:"field"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.False(t, result.Success)
			assert.Equal(t, http.StatusOK, response.Code)
			assert.Equal(t, "PHONE_CONFLICT", result.Code)
			assert.Equal(t, tc.field, result.Field)

			stored, err := model.GetUserById(user.Id, false)
			require.NoError(t, err)
			assert.Nil(t, stored.Phone, "冲突时不得写入号码")
			assert.Equal(t, originalUsername, stored.Username)
			assert.Equal(t, originalDisplayName, stored.DisplayName)

			// 冲突也计一次真实改号尝试：首次已扣 1 次，再打 4 次用满 5 次额度，
			// 第 6 次应被限流，而不是无限次免费返回 PHONE_CONFLICT。
			for range 4 {
				repeat := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
					tc.body, "", identity, UpdateSelf)
				assert.Equal(t, http.StatusOK, repeat.Code, repeat.Body.String())
				var repeated struct {
					Success bool   `json:"success"`
					Code    string `json:"code"`
				}
				require.NoError(t, common.Unmarshal(repeat.Body.Bytes(), &repeated))
				assert.False(t, repeated.Success)
				assert.Equal(t, "PHONE_CONFLICT", repeated.Code)
			}
			limited := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
				tc.body, "", identity, UpdateSelf)
			var limitedResult struct {
				Code string `json:"code"`
			}
			require.NoError(t, common.Unmarshal(limited.Body.Bytes(), &limitedResult))
			assert.Equal(t, http.StatusTooManyRequests, limited.Code)
			assert.Equal(t, "PHONE_RATE_LIMITED", limitedResult.Code)
		})
	}
}

// 整对象回填：phone 与当前值相同时视为回显，不得与其它字段冲突，其它字段照常生效。
func TestUpdateSelfAllowsEchoingPhoneWithOtherFields(t *testing.T) {
	user, identity := setupPhoneForkTest(t)
	phone := "13956026852"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("phone", phone).Error)

	response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
		`{"phone":"13956026852","username":"echo-renamed","display_name":"回填后的名字"}`,
		"", identity, UpdateSelf)
	var result struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())

	stored, err := model.GetUserById(user.Id, false)
	require.NoError(t, err)
	require.NotNil(t, stored.Phone)
	assert.Equal(t, phone, *stored.Phone, "回显不得改动号码")
	assert.Equal(t, "echo-renamed", stored.Username)
	assert.Equal(t, "回填后的名字", stored.DisplayName)
}

// 空密码表示「不改密码」，与 phone 同现不算冲突（README 里的回填例外）。
func TestUpdateSelfAllowsPhoneWithBlankPassword(t *testing.T) {
	user, identity := setupPhoneForkTest(t)
	response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
		`{"phone":"13956026852","password":""}`, "", identity, UpdateSelf)
	var result struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success, response.Body.String())

	stored, err := model.GetUserById(user.Id, false)
	require.NoError(t, err)
	require.NotNil(t, stored.Phone)
	assert.Equal(t, "13956026852", *stored.Phone)
}

// 改号限流：PHONE_TAKEN 会泄露号码注册状态，必须限制枚举速率。
func TestUpdateSelfRateLimitsPhoneChanges(t *testing.T) {
	user, identity := setupPhoneForkTest(t)
	for i := range 5 {
		body := fmt.Sprintf(`{"phone":"1395602%04d"}`, i)
		response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
			body, "", identity, UpdateSelf)
		var result struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.True(t, result.Success, "第 %d 次改号应放行：%s", i+1, response.Body.String())
	}

	response := securityEnrollmentRequest(http.MethodPut, "/api/user/self",
		`{"phone":"13956029999"}`, "", identity, UpdateSelf)
	var result struct {
		Success bool   `json:"success"`
		Code    string `json:"code"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.False(t, result.Success)
	assert.Equal(t, http.StatusTooManyRequests, response.Code)
	assert.Equal(t, "PHONE_RATE_LIMITED", result.Code)
	assert.NotEmpty(t, response.Header().Get("Retry-After"))

	stored, err := model.GetUserById(user.Id, false)
	require.NoError(t, err)
	require.NotNil(t, stored.Phone)
	assert.Equal(t, "13956020004", *stored.Phone, "被限流的请求不得写库")
}
