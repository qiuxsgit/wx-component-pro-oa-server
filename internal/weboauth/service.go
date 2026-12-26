// Package weboauth implements one-time browser authorization and identity exchange.
package weboauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/openkey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/unionidentity"
)

var (
	ErrRequest = errors.New("oauth: invalid request")
	ErrGrant   = errors.New("oauth: invalid or consumed grant")
)

const (
	launchTTL = 60 * time.Second
	stateTTL  = 10 * time.Minute
	codeTTL   = 60 * time.Second
)

var (
	validOpaque   = regexp.MustCompile(`^[a-zA-Z0-9_-]{43}$`)
	validPKCE     = regexp.MustCompile(`^[a-zA-Z0-9_.~-]{43,128}$`)
	wechatState   = regexp.MustCompile(`^[a-f0-9]{64}$`)
	businessState = regexp.MustCompile(`^[A-Za-z0-9_.~-]{1,128}$`)
)

type StateStore interface {
	Put(context.Context, string, []byte, time.Duration) error
	Read(context.Context, string) ([]byte, error)
	Consume(context.Context, string, []byte) (bool, error)
}

type Keys interface {
	Active(context.Context, string) (openkey.Key, error)
}

type Platform interface {
	ConsoleOrigins(context.Context) (provider.Origins, error)
	Account(context.Context, string, string, string, string) (provider.Authorization, error)
	ExchangeOAuth(context.Context, string, string, string, string) (provider.Identity, error)
}

type Identities interface {
	Save(context.Context, Identity) error
}

type Service struct {
	state  StateStore
	keys   Keys
	wechat Platform
	users  Identities
}

type AuthorizeInput struct {
	State     string `json:"state"`
	Challenge string `json:"code_challenge"`
	Method    string `json:"code_challenge_method"`
}

type Launch struct {
	URL     string `json:"authorize_url"`
	Expires int    `json:"expires_in"`
}

type StartResult struct{ URL, State, Browser string }

type CompleteInput struct {
	State string `json:"state"`
	Code  string `json:"code,omitempty"`
	AppID string `json:"appid,omitempty"`
}

type Identity struct {
	scope   *unionidentity.Scope
	AppID   string  `json:"appid"`
	OpenID  string  `json:"openid"`
	UnionID *string `json:"unionid"`
}

type pending struct {
	OpenAccount *provider.OpenAccount
	AccessKey   string
	TenantID    string
	AppID       string
	Callback    string
	State       string
	Challenge   string
	Browser     string
	Binding     string
}

type grant struct {
	Pending  pending
	Identity Identity
}

func New(store StateStore, keys Keys, wechat Platform, users Identities) *Service {
	return &Service{state: store, keys: keys, wechat: wechat, users: users}
}

// AuthOrigin 每次从服务商读取授权地址，不在并发请求之间共享可变配置。
func (s *Service) AuthOrigin(ctx context.Context) (string, error) {
	origins, err := s.wechat.ConsoleOrigins(ctx)
	if err != nil {
		return "", err
	}
	auth := origins.Auth
	if auth == "" || auth == origins.Console || auth == origins.OA || openkey.Origin(auth, true) != auth {
		return "", provider.ErrUnavailable
	}
	return auth, nil
}

func opaque() string {
	var raw [32]byte
	rand.Read(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

func (s *Service) Authorize(ctx context.Context, k openkey.Key, in AuthorizeInput) (Launch, error) {
	if !k.OAuth {
		return Launch{}, provider.ErrForbidden
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(in.Challenge)
	if !businessState.MatchString(in.State) || !validOpaque.MatchString(in.Challenge) || err != nil || len(decoded) != 32 || in.Method != "S256" {
		return Launch{}, ErrRequest
	}
	if _, err := s.wechat.Account(ctx, k.TenantID, k.AppID, "oauth", k.Binding); err != nil {
		return Launch{}, err
	}
	origin, err := s.AuthOrigin(ctx)
	if err != nil {
		return Launch{}, err
	}
	ticket := opaque()
	p := pending{AccessKey: k.AccessKey, Binding: k.Binding, TenantID: k.TenantID, AppID: k.AppID, Callback: k.CallbackURL, State: in.State, Challenge: in.Challenge}
	if err := s.put(ctx, "launch:"+ticket, p, launchTTL); err != nil {
		return Launch{}, err
	}
	return Launch{URL: origin + "/oauth/authorize?ticket=" + ticket, Expires: int(launchTTL.Seconds())}, nil
}

func (s *Service) Start(ctx context.Context, ticket, host string) (StartResult, error) {
	var p pending
	raw, err := s.load(ctx, "launch:", ticket, &p)
	if err != nil {
		return StartResult{}, err
	}
	origin, err := s.AuthOrigin(ctx)
	if err != nil {
		return StartResult{}, err
	}
	if origin != "https://"+host {
		return StartResult{}, ErrGrant
	}
	if err := s.consume(ctx, "launch:"+ticket, raw); err != nil {
		return StartResult{}, err
	}
	if err := s.active(ctx, p); err != nil {
		return StartResult{}, err
	}
	authorization, err := s.wechat.Account(ctx, p.TenantID, p.AppID, "oauth", p.Binding)
	if err != nil {
		return StartResult{}, err
	}
	var stateBytes [32]byte
	rand.Read(stateBytes[:])
	state, browser := hex.EncodeToString(stateBytes[:]), opaque()
	p.OpenAccount = authorization.OpenAccount
	p.Browser = sha256Text(browser)
	if err := s.put(ctx, "state:"+state, p, stateTTL); err != nil {
		return StartResult{}, err
	}
	// WeChat documents this order and #wechat_redirect.
	address := "https://open.weixin.qq.com/connect/oauth2/authorize?appid=" + url.QueryEscape(p.AppID) +
		"&redirect_uri=" + url.QueryEscape(origin+"/h5/oauth/callback") + "&response_type=code&scope=snsapi_userinfo&state=" + state +
		"&component_appid=" + url.QueryEscape(authorization.ComponentAppID) + "#wechat_redirect"
	return StartResult{URL: address, State: state, Browser: browser}, nil
}

func (s *Service) Complete(ctx context.Context, in CompleteInput, browser string) (string, error) {
	var p pending
	if !validOpaque.MatchString(browser) || len(in.Code) > 256 {
		return "", ErrGrant
	}
	raw, err := s.load(ctx, "state:", in.State, &p)
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare([]byte(p.Browser), []byte(sha256Text(browser))) != 1 || in.AppID != "" && in.AppID != p.AppID {
		return "", ErrGrant
	}
	if err := s.consume(ctx, "state:"+in.State, raw); err != nil {
		return "", err
	}
	if err := s.active(ctx, p); err != nil {
		return errorRedirect(p, err)
	}
	if in.Code == "" || in.Code == "authdeny" {
		return redirect(p, "error", "access_denied"), nil
	}
	if !validSnapshot(p.OpenAccount) {
		return errorRedirect(p, provider.ErrUnavailable)
	}
	remote, err := s.wechat.ExchangeOAuth(ctx, p.TenantID, p.AppID, in.Code, p.Binding)
	if err != nil {
		return errorRedirect(p, err)
	}
	if err := s.active(ctx, p); err != nil {
		return errorRedirect(p, err)
	}
	if !p.OpenAccount.Same(remote.OpenAccount) {
		return errorRedirect(p, provider.ErrUnavailable)
	}
	current, err := s.wechat.Account(ctx, p.TenantID, p.AppID, "oauth", p.Binding)
	if err != nil {
		return errorRedirect(p, err)
	}
	if !p.OpenAccount.Same(current.OpenAccount) {
		return errorRedirect(p, provider.ErrUnavailable)
	}
	id := Identity{AppID: p.AppID, OpenID: remote.OpenID, UnionID: remote.UnionID}
	if id.UnionID != nil && strings.TrimSpace(*id.UnionID) == "" {
		id.UnionID = nil
	}
	if p.OpenAccount.Bound() {
		tid, err := strconv.ParseInt(p.TenantID, 10, 64)
		if err != nil {
			return errorRedirect(p, err)
		}
		id.scope = &unionidentity.Scope{TenantID: tid, AppID: p.AppID, Ownership: p.Binding, BindingID: p.OpenAccount.BindingID, OpenAppID: p.OpenAccount.OpenAppID}
	}
	if p.OpenAccount.Legacy() || p.OpenAccount.Bound() {
		if err := s.users.Save(ctx, id); err != nil {
			return redirect(p, "error", "server_error"), nil
		}
	}
	code := opaque()
	p.Browser = ""
	if err := s.put(ctx, "code:"+code, grant{Pending: p, Identity: id}, codeTTL); err != nil {
		return errorRedirect(p, err)
	}
	return redirect(p, "code", code), nil
}

func (s *Service) Exchange(ctx context.Context, k openkey.Key, code, verifier string) (Identity, error) {
	if !k.OAuth {
		return Identity{}, provider.ErrForbidden
	}
	if code == "" || verifier == "" {
		return Identity{}, ErrRequest
	}
	if !validPKCE.MatchString(verifier) {
		return Identity{}, ErrGrant
	}
	var g grant
	raw, err := s.load(ctx, "code:", code, &g)
	if err != nil {
		return Identity{}, err
	}
	p := g.Pending
	if !sameKey(k, p) || subtle.ConstantTimeCompare([]byte(p.Challenge), []byte(sha256Text(verifier))) != 1 {
		return Identity{}, ErrGrant
	}
	current, err := s.wechat.Account(ctx, k.TenantID, k.AppID, "oauth", k.Binding)
	if err != nil {
		return Identity{}, err
	}
	if !validSnapshot(current.OpenAccount) || !p.OpenAccount.Same(current.OpenAccount) {
		return Identity{}, ErrGrant
	}
	if err := s.active(ctx, p); err != nil {
		return Identity{}, err
	}
	if err := s.consume(ctx, "code:"+code, raw); err != nil {
		return Identity{}, err
	}
	return g.Identity, nil
}

func validSnapshot(o *provider.OpenAccount) bool {
	return o.Legacy() || o.Bound() || o.State == "unbound" && o.BindingID != "" && o.OpenAppID == ""
}

func (s *Service) active(ctx context.Context, p pending) error {
	k, err := s.keys.Active(ctx, p.AccessKey)
	if err != nil {
		return err
	}
	if !sameKey(k, p) {
		return provider.ErrForbidden
	}
	return nil
}

func sameKey(k openkey.Key, p pending) bool {
	return k.OAuth && k.AccessKey == p.AccessKey && k.TenantID == p.TenantID && k.AppID == p.AppID && k.Binding == p.Binding && k.CallbackURL == p.Callback
}

func redirect(p pending, name, value string) string {
	return p.Callback + "?" + url.Values{name: {value}, "state": {p.State}}.Encode()
}

func errorRedirect(p pending, err error) (string, error) {
	if errors.Is(err, provider.ErrInvalidIdentity) {
		return redirect(p, "error", "server_error"), nil
	}
	if errors.Is(err, provider.ErrForbidden) || errors.Is(err, openkey.ErrClient) {
		return redirect(p, "error", "access_denied"), nil
	}
	return redirect(p, "error", "temporarily_unavailable"), nil
}

func sha256Text(value string) string {
	hash := sha256.Sum256([]byte(value))
	return base64.RawURLEncoding.EncodeToString(hash[:])
}

func (s *Service) load(ctx context.Context, prefix, id string, value any) ([]byte, error) {
	valid := validOpaque
	if prefix == "state:" {
		valid = wechatState
	}
	if !valid.MatchString(id) {
		return nil, ErrGrant
	}
	raw, err := s.state.Read(ctx, prefix+id)
	if err != nil {
		return nil, err
	}
	return raw, json.Unmarshal(raw, value)
}

func (s *Service) put(ctx context.Context, key string, value any, ttl time.Duration) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.state.Put(ctx, key, raw, ttl)
}

func (s *Service) consume(ctx context.Context, key string, raw []byte) error {
	ok, err := s.state.Consume(ctx, key, raw)
	if err == nil && !ok {
		return ErrGrant
	}
	return err
}
