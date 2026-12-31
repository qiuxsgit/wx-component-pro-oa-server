// Package provider calls the service provider's signed internal API.
package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

var (
	ErrSession         = errors.New("provider: session expired")
	ErrForbidden       = errors.New("provider: account unavailable")
	ErrUnavailable     = errors.New("provider: temporarily unavailable")
	ErrInvalidIdentity = errors.New("provider: invalid WeChat identity")
)

type Client struct {
	base   string
	signer *accesskey.Signer
	http   *http.Client
}

type Origins struct {
	Console string `json:"console_origin"`
	OA      string `json:"oa_console_origin"`
	Auth    string `json:"oa_auth_origin"`
}

func (c *Client) ConsoleOrigins(ctx context.Context) (Origins, error) {
	var result Origins
	err := c.call(ctx, "origins", struct{}{}, &result)
	return result, err
}

type Handoff struct {
	TenantID string `json:"tenant_id"`
	AppID    string `json:"appid,omitempty"`
	Page     string `json:"page"`
	State    string `json:"state"`
	Verifier string `json:"verifier"`
	Code     string `json:"code"`
}
type Reference struct {
	Session string `json:"session"`
	MaxAge  int    `json:"session_max_age"`
}

func (c *Client) Redeem(ctx context.Context, in Handoff) (Reference, error) {
	var ref Reference
	err := c.call(ctx, "handoff", in, &ref)
	return ref, err
}

type Site struct {
	PlatformName    string `json:"platform_name"`
	IconURL         string `json:"icon_url"`
	WechatName      string `json:"wechat_name"`
	WechatGuide     string `json:"wechat_guide"`
	WechatQRCodeURL string `json:"wechat_qrcode_url"`
}

func (c *Client) Site(ctx context.Context) (Site, error) {
	var result Site
	err := c.call(ctx, "site", struct{}{}, &result)
	return result, err
}

type Account struct {
	HeadImg string `json:"head_img"`
	AppID   string `json:"appid"`
	Name    string `json:"name"`
	Type    string `json:"type"`
}

type Operator struct {
	OpenAccount    *OpenAccount `json:"open_account,omitempty"`
	ServiceAccount bool         `json:"service_account"`
	Verified       bool         `json:"verified"`
	Nickname       string       `json:"nickname"`
	PhoneMasked    string       `json:"phone_masked"`
	WorkspaceName  string       `json:"workspace_name"`
	Actor          string       `json:"actor"`
	Permissions    []string     `json:"permissions"`
	FuncIDs        []int        `json:"func_ids"`
	AIAvailable    bool         `json:"ai_available"`
	OperatorID     string       `json:"operator_id"`
	SessionMaxAge  int          `json:"session_max_age,omitempty"`
	Binding        string       `json:"binding,omitempty"`
	CanManageKeys  bool         `json:"can_manage_keys"`
	Accounts       []Account    `json:"accounts"`
}

type scope struct {
	TenantID   string `json:"tenant_id"`
	AppID      string `json:"appid"`
	Capability string `json:"capability,omitempty"`
	Binding    string `json:"binding,omitempty"`
}

func New(base, key, secret string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || base != u.Scheme+"://"+u.Host {
		return nil, errors.New("PROVIDER_URL must be an HTTPS origin (loopback HTTP is allowed)")
	}
	loopback := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback) {
		return nil, errors.New("PROVIDER_URL must be an HTTPS origin (loopback HTTP is allowed)")
	}
	if !regexp.MustCompile(`^ak_[A-Za-z0-9_-]{1,29}$`).MatchString(key) || secret == "" {
		return nil, errors.New("invalid provider service credentials")
	}
	return &Client{base: base, signer: accesskey.NewSigner(key, secret), http: &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) Session(ctx context.Context, tid, appID, session string) (Operator, error) {
	var result Operator
	if session == "" {
		return result, ErrSession
	}
	err := c.call(ctx, "session", struct {
		scope
		Session string `json:"session"`
	}{scope: scope{TenantID: tid, AppID: appID}, Session: session}, &result)
	if err == nil && result.OperatorID == "" {
		return Operator{}, ErrUnavailable
	}
	return result, err
}

type Authorization struct {
	OpenAccount    *OpenAccount `json:"open_account,omitempty"`
	FuncIDs        []int        `json:"func_ids,omitempty"`
	ServiceAccount bool         `json:"service_account,omitempty"`
	Verified       bool         `json:"verified,omitempty"`
	ComponentAppID string       `json:"component_appid"`
	Binding        string       `json:"binding"`
}

func (c *Client) Account(ctx context.Context, tid, appID, capability, binding string) (Authorization, error) {
	var result Authorization
	err := c.call(ctx, "account", scope{tid, appID, capability, binding}, &result)
	if err == nil && (result.ComponentAppID == "" || result.Binding == "" || binding != "" && binding != result.Binding) {
		err = ErrUnavailable
	}
	return result, err
}

func (c *Client) Token(ctx context.Context, tid, appID, binding string) (string, error) {
	var result struct {
		AccessToken string `json:"access_token"`
	}
	err := c.call(ctx, "authorizer-token", scope{tid, appID, "jssdk", binding}, &result)
	if err == nil && result.AccessToken == "" {
		err = ErrUnavailable
	}
	return result.AccessToken, err
}

type Identity struct {
	OpenAccount *OpenAccount `json:"open_account,omitempty"`
	OpenID      string       `json:"openid"`
	UnionID     *string      `json:"unionid"`
}

func (c *Client) ExchangeOAuth(ctx context.Context, tid, appID, code, binding string) (Identity, error) {
	var result Identity
	err := c.call(ctx, "oauth-exchange", struct {
		scope
		Code string `json:"code"`
	}{scope: scope{TenantID: tid, AppID: appID, Binding: binding}, Code: code}, &result)
	if err == nil && result.OpenID == "" {
		err = ErrInvalidIdentity
	}
	return result, err
}

// Operation binds the original workspace request to the verified OA account.
type Operation struct {
	TenantID string            `json:"tenant_id"`
	AppID    string            `json:"appid"`
	Binding  string            `json:"binding"`
	Session  string            `json:"session"`
	Method   string            `json:"method"`
	Path     string            `json:"path"`
	Headers  map[string]string `json:"headers"`
	Body     []byte            `json:"body"`
}

// Operate returns the response stream, including partial media and AI events.
func (c *Client) Operate(ctx context.Context, op Operation) (*http.Response, error) {
	return c.signedPost(ctx, "operations", op)
}

func (c *Client) signedPost(ctx context.Context, endpoint string, input any) (*http.Response, error) {
	body, err := json.Marshal(input)
	if err != nil {
		return nil, ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/internal/oa/"+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	if err := c.signer.Sign(req, body); err != nil {
		return nil, ErrUnavailable
	}
	return c.http.Do(req)
}

func (c *Client) call(ctx context.Context, endpoint string, input, output any) error {
	budget := 5 * time.Second
	if endpoint == "oauth-exchange" || endpoint == "authorizer-token" {
		budget = 34 * time.Second // Up to three bounded WeChat calls, including an explicit token rejection retry.
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	return c.Call(ctx, endpoint, input, output)
}

func (c *Client) Call(ctx context.Context, endpoint string, input, output any) error {
	resp, err := c.signedPost(ctx, endpoint, input)
	if err != nil {
		return ErrUnavailable
	}
	defer resp.Body.Close() //nolint:errcheck // read-only response body
	if resp.StatusCode != http.StatusOK {
		return ErrUnavailable
	}
	var envelope struct {
		Code    int             `json:"code"`
		SubCode int             `json:"subCode"`
		Data    json.RawMessage `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&envelope) != nil {
		return ErrUnavailable
	}
	switch {
	case (endpoint == "session" || endpoint == "workspace-session" || endpoint == "handoff" || endpoint == "message-access") && envelope.Code == 401 && envelope.SubCode == 40101:
		return ErrSession
	case endpoint == "authorizer-token" && envelope.Code == 502 && envelope.SubCode == 50202:
		return &wxopen.APIError{ErrCode: 61004}
	case endpoint == "oauth-exchange" && envelope.Code == 502 && envelope.SubCode == 50201:
		return ErrInvalidIdentity
	case envelope.Code == 403 || envelope.Code == 404:
		return ErrForbidden
	case envelope.Code != 200 || json.Unmarshal(envelope.Data, output) != nil:
		return ErrUnavailable
	default:
		return nil
	}
}

type WorkspaceAccount struct {
	Account
	Binding string `json:"binding"`
}

type Workspace struct {
	OperatorID    string             `json:"operator_id"`
	WorkspaceName string             `json:"workspace_name"`
	Role          string             `json:"role"`
	Permissions   []string           `json:"permissions"`
	SessionMaxAge int                `json:"session_max_age"`
	Accounts      []WorkspaceAccount `json:"accounts"`
	CanTakeOver   bool               `json:"can_take_over"`
}

// creatorID 仅在核验已共享选题的接管资格时传入。
func (c *Client) WorkspaceSession(ctx context.Context, tid, session, creatorID string) (Workspace, error) {
	var result Workspace
	if session == "" {
		return result, ErrSession
	}
	err := c.call(ctx, "workspace-session", struct {
		TenantID  string `json:"tenant_id"`
		Session   string `json:"session"`
		CreatorID string `json:"creator_id,omitempty"`
	}{tid, session, creatorID}, &result)
	if err == nil && result.OperatorID == "" {
		return Workspace{}, ErrUnavailable
	}
	return result, err
}
