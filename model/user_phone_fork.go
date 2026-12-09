package model

// [FORK] GetUserPhoneFork 读取用户当前手机号；NULL 返回 nil。
// 仅用于把「与当前值相同的 phone」识别成回显，不参与任何写路径。
func GetUserPhoneFork(userId int) (*string, error) {
	var user User
	if err := DB.Select("phone").First(&user, userId).Error; err != nil {
		return nil, err
	}
	return user.Phone, nil
}
