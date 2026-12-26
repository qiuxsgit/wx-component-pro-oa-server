package officialcontent

import (
	"context"
	"errors"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/unionidentity"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

var ErrUnionBindingChanged = errors.New("开放平台绑定已变化，请重试")

func (s *Service) LookupUnionID(ctx context.Context, scope Scope, openID string) (string, error) {
	a := provider.Current(ctx)
	o := a.OpenAccount
	if !o.Bound() || a.TenantID != scope.TenantID || a.AppID != scope.AppID || a.Binding == "" {
		return "", ErrUnionBindingChanged
	}
	key := unionidentity.Scope{TenantID: scope.TenantID, AppID: scope.AppID, Ownership: a.Binding, BindingID: o.BindingID, OpenAppID: o.OpenAppID}
	value, err := s.Unions.Lookup(ctx, key, openID)
	if err != nil {
		return "", err
	}
	miss := value == ""
	if miss {
		if !a.Verified {
			return "", ErrPermission
		}
		token, err := s.fanToken(ctx, scope)
		if err != nil {
			return "", err
		}
		value, err = s.Wx.FanUnionID(ctx, token, openID)
		if err != nil {
			var apiErr *wxopen.APIError
			if errors.As(err, &apiErr) && apiErr.ErrCode == 48001 {
				return "", ErrPermission
			}
			return "", provider.ErrUnavailable
		}
	}
	current, err := a.Client.AccountAccess(ctx, scope.TenantID, scope.AppID, a.Binding)
	if err != nil {
		return "", err
	}
	if !o.Same(current.OpenAccount) {
		return "", ErrUnionBindingChanged
	}
	if !miss {
		return value, nil
	}
	if !current.Verified || !fanAuthorized(current) {
		return "", ErrPermission
	}
	if value == "" {
		return "", nil
	}
	tx, err := s.Unions.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback() //nolint:errcheck // No-op after commit.
	conflict, err := s.collectFan(ctx, tx, scope, openID, value)
	if err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	if conflict {
		return "", unionidentity.ErrConflict
	}
	return value, nil
}
