package provider

import (
	"context"
	"slices"
	"strconv"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/authorizer"
)

// MCPGrant is the scoped identity used to recheck a token, never its bearer credential.
type MCPGrant struct {
	TenantID int64  `json:"tenant_id,string"`
	UserID   int64  `json:"user_id,string"`
	TokenID  int64  `json:"token_id,string"`
	Version  int    `json:"version"`
	AppID    string `json:"appid"`
	Binding  string `json:"binding"`
	Tool     string `json:"tool"`
}

func (g MCPGrant) Check(ctx context.Context, c *Client) error {
	return c.call(ctx, "mcp-access", g, &struct{}{})
}

type OpenAccount struct {
	State     string `json:"state"`
	BindingID string `json:"binding_id"`
	OpenAppID string `json:"open_appid"`
}

func (o *OpenAccount) Legacy() bool {
	return o == nil || o.State == "unmanaged"
}

func (o *OpenAccount) Bound() bool {
	return o != nil && o.State == "bound" && o.BindingID != "" && o.OpenAppID != ""
}

func (o *OpenAccount) Same(other *OpenAccount) bool {
	return o.Legacy() && other.Legacy() || o != nil && other != nil && *o == *other
}

type Access struct {
	OpenAccount              *OpenAccount
	MCP                      *MCPGrant
	TenantID, UserID         int64
	AppID, Actor, Binding    string
	Permissions              []string
	AIAvailable              bool
	ServiceAccount, Verified bool
	task                     bool
	FuncIDs                  []int
	Session                  string
	Client                   *Client
}

type accessKey struct{}

func WithAccess(ctx context.Context, a Access) context.Context {
	return context.WithValue(ctx, accessKey{}, a)
}

func Current(ctx context.Context) Access { a, _ := ctx.Value(accessKey{}).(Access); return a }

// AccountAccess is for background synchronization only. It confers no user rights.
func (c *Client) AccountAccess(ctx context.Context, tenantID int64, appID, binding string) (Access, error) {
	if binding == "" {
		return Access{}, ErrForbidden
	}
	info, err := c.Account(ctx, strconv.FormatInt(tenantID, 10), appID, "operations", binding)
	if err != nil {
		return Access{}, err
	}
	return Access{OpenAccount: info.OpenAccount, Client: c, TenantID: tenantID, AppID: appID, Binding: binding, FuncIDs: info.FuncIDs, ServiceAccount: info.ServiceAccount, Verified: info.Verified}, nil
}

// TaskAccess retrieves the creator's current rights without storing or renewing a session.
func (c *Client) TaskAccess(ctx context.Context, tenantID, userID int64, appID, binding string) (Access, error) {
	if userID <= 0 || binding == "" {
		return Access{}, ErrForbidden
	}
	uid := strconv.FormatInt(userID, 10)
	var op Operator
	err := c.call(ctx, "task-access", struct {
		scope
		UserID string `json:"user_id"`
	}{scope{TenantID: strconv.FormatInt(tenantID, 10), AppID: appID, Binding: binding}, uid}, &op)
	if err != nil {
		return Access{}, err
	}
	if op.OperatorID != uid || op.Binding != binding {
		return Access{}, ErrForbidden
	}
	return Access{
		Client: c, TenantID: tenantID, UserID: userID, AppID: appID, Binding: binding, Actor: op.Actor, task: true,
		OpenAccount: op.OpenAccount, Permissions: op.Permissions, FuncIDs: op.FuncIDs, ServiceAccount: op.ServiceAccount, Verified: op.Verified,
	}, nil
}

func (a Access) Check(ctx context.Context, permission string) error {
	var permissions []string
	if a.task {
		current, err := a.Client.TaskAccess(ctx, a.TenantID, a.UserID, a.AppID, a.Binding)
		if err != nil {
			return err
		}
		permissions = current.Permissions
	} else {
		if a.UserID == 0 {
			return ErrForbidden
		}
		op, err := a.Client.Session(ctx, strconv.FormatInt(a.TenantID, 10), a.AppID, a.Session)
		if err != nil {
			return err
		}
		if op.Binding != a.Binding || op.OperatorID != strconv.FormatInt(a.UserID, 10) {
			return ErrForbidden
		}
		permissions = op.Permissions
	}
	if permission != "" && !slices.Contains(permissions, permission) {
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

type SyncAccount struct {
	TenantID int64  `json:"tenant_id,string"`
	AppID    string `json:"appid"`
	Binding  string `json:"binding"`
}

func (c *Client) SyncAccounts(ctx context.Context, after string) ([]SyncAccount, error) {
	var accounts []SyncAccount
	err := c.call(ctx, "sync-accounts", map[string]string{"after": after}, &accounts)
	return accounts, err
}

// ConfirmMCPPush consumes a user-bound approval request through the provider.
func (a Access) ConfirmMCPPush(ctx context.Context, ticket string, draftID int64, revision string) error {
	if a.Client == nil || a.Session == "" || a.UserID <= 0 || ticket == "" || revision == "" {
		return ErrForbidden
	}
	return a.Client.Call(ctx, "mcp-confirm", map[string]string{
		"tenant_id": strconv.FormatInt(a.TenantID, 10), "appid": a.AppID, "session": a.Session, "binding": a.Binding,
		"ticket": ticket, "draft_id": strconv.FormatInt(draftID, 10), "revision": revision,
	}, &struct{}{})
}

// MessageGrant 仅传复核所需的身份和目标版本，不向服务商传消息正文。
type MessageGrant struct {
	TenantID        int64  `json:"tenant_id,string"`
	AppID           string `json:"appid"`
	Binding         string `json:"binding"`
	Source          string `json:"source"`
	ActorID         int64  `json:"actor_id,string"`
	Session         string `json:"session,omitempty"`
	Kind            string `json:"kind"`
	Action          string `json:"action"`
	TargetAppID     string `json:"target_appid,omitempty"`
	TargetOwnership string `json:"target_ownership,omitempty"`
}
type MessageTarget struct {
	AppID     string `json:"appid"`
	Name      string `json:"name"`
	Ownership string `json:"ownership"`
}

func (c *Client) MessageAccess(ctx context.Context, g MessageGrant) (Access, []MessageTarget, error) {
	var result struct {
		Authorization
		Targets []MessageTarget `json:"targets"`
	}
	err := c.call(ctx, "message-access", g, &result)
	return Access{TenantID: g.TenantID, AppID: g.AppID, Binding: g.Binding, ServiceAccount: result.ServiceAccount, Verified: result.Verified, FuncIDs: result.FuncIDs, Client: c}, result.Targets, err
}
