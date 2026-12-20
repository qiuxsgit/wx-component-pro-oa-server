package authorizer

import "errors"

const AuthStatusAuthorized int8 = 1
const AuthStatusUnauthorized int8 = 0

var ErrNotFound = errors.New("微信账号不存在")
var ErrNeedReauth = errors.New("请重新授权微信账号")

type Profile struct {
	AppID       string
	AccountType int8
	AuthStatus  int8
	FuncIDs     []int
}
