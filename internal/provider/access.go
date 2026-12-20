package provider

import (
	"context"
	"slices"
	"strconv"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/authorizer"
)

type Access struct {
	TenantID, UserID      int64
	AppID, Actor, Binding string
	Permissions           []string
	AIAvailable           bool
	FuncIDs               []int
	Session               string
	Client                *Client
}

type accessKey struct{}

func WithAccess(ctx context.Context, a Access) context.Context {
	return context.WithValue(ctx, accessKey{}, a)
}

func Current(ctx context.Context) Access { a, _ := ctx.Value(accessKey{}).(Access); return a }
func (a Access) Check(ctx context.Context, permission string) error {
	op, err := a.Client.Session(ctx, strconv.FormatInt(a.TenantID, 10), a.AppID, a.Session)
	if err != nil {
		return err
	}
	if op.Binding != a.Binding || op.OperatorID != strconv.FormatInt(a.UserID, 10) || permission != "" && !slices.Contains(op.Permissions, permission) {
		return ErrForbidden
	}
	return nil
}

func (c *Client) GetProfile(ctx context.Context, app string) (*authorizer.Profile, error) {
	a := Current(ctx)
	if a.AppID != app || a.Binding == "" {
		return nil, ErrForbidden
	}
	return &authorizer.Profile{AppID: app, AccountType: 1, AuthStatus: authorizer.AuthStatusAuthorized, FuncIDs: a.FuncIDs}, nil
}

func (c *Client) authorizerToken(ctx context.Context, app string, invalidate bool) (string, error) {
	a := Current(ctx)
	if a.AppID != app || a.Binding == "" {
		return "", ErrForbidden
	}
	var out struct {
		Token string `json:"access_token"`
	}
	err := c.call(ctx, "authorizer-token", struct {
		scope
		Invalidate bool `json:"invalidate"`
	}{scope{strconv.FormatInt(a.TenantID, 10), app, "operations", a.Binding}, invalidate}, &out)
	if err != nil {
		return "", err
	}
	if !invalidate && out.Token == "" {
		return "", ErrUnavailable
	}
	return out.Token, nil
}

type Tokens struct{ Client *Client }

func (t Tokens) Token(ctx context.Context, app string) (string, error) {
	return t.Client.authorizerToken(ctx, app, false)
}

func (t Tokens) Invalidate(ctx context.Context, app string) error {
	_, err := t.Client.authorizerToken(ctx, app, true)
	return err
}
