// Package openkey owns credentials issued to external OA integrations.
package openkey

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-common/secretbox"
)

var (
	ErrConfig   = errors.New("openkey: invalid configuration")
	ErrClient   = errors.New("openkey: invalid client")
	ErrNotFound = errors.New("openkey: key not found")
)

type Config struct {
	Name         string     `json:"name"`
	OAuth        bool       `json:"oauth"`
	JSSDK        bool       `json:"jssdk"`
	CallbackURL  string     `json:"callback_url"`
	Origins      []string   `json:"allowed_origins"`
	ExpiresAt    *time.Time `json:"expires_at"`
	ClientPublic []byte     `json:"client_public_key"`
}

type Key struct {
	ID          string     `json:"id"`
	TenantID    string     `json:"tenant_id"`
	Binding     string     `json:"-"`
	AppID       string     `json:"appid"`
	AccessKey   string     `json:"access_key"`
	Name        string     `json:"name"`
	OAuth       bool       `json:"oauth"`
	JSSDK       bool       `json:"jssdk"`
	CallbackURL string     `json:"callback_url"`
	Origins     []string   `json:"allowed_origins"`
	ExpiresAt   *time.Time `json:"expires_at"`
	RevokedAt   *time.Time `json:"revoked_at"`
	CreatedAt   time.Time  `json:"created_at"`
	secret      string
}

type Issued struct {
	ID           string `json:"id"`
	AccessKey    string `json:"access_key"`
	ServerPublic []byte `json:"server_public_key"`
}

type Repository interface {
	Insert(context.Context, *Key, string) error
	List(context.Context, string, string) ([]Key, error)
	Find(context.Context, string) (Key, error)
	Revoke(context.Context, string, string, string, string, time.Time) error
}

type Nonces interface {
	ClaimNonce(context.Context, string, time.Duration) (bool, error)
}

type Service struct {
	repo   Repository
	box    *secretbox.Box
	nonces Nonces
}

func New(repo Repository, box *secretbox.Box, nonces Nonces) *Service {
	return &Service{repo: repo, box: box, nonces: nonces}
}

func (s *Service) Create(ctx context.Context, tid, appID, operator, binding string, config Config) (Issued, error) {
	now := time.Now().UTC()
	name := strings.TrimSpace(config.Name)
	if binding == "" || name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 || (!config.OAuth && !config.JSSDK) ||
		(config.ExpiresAt != nil && (!config.ExpiresAt.After(now) || config.ExpiresAt.Year() > 9999)) {
		return Issued{}, ErrConfig
	}
	if config.OAuth != (config.CallbackURL != "") || config.OAuth && !validCallback(config.CallbackURL) ||
		config.JSSDK != (len(config.Origins) > 0) || len(config.Origins) > 50 {
		return Issued{}, ErrConfig
	}
	origins := make([]string, 0, len(config.Origins))
	for _, raw := range config.Origins {
		origin := Origin(raw, true)
		if origin == "" {
			return Issued{}, ErrConfig
		}
		origins = append(origins, origin)
	}
	slices.Sort(origins)
	origins = slices.Compact(origins)
	ak, secret, public, err := accesskey.Issue(config.ClientPublic)
	if errors.Is(err, accesskey.ErrPublicKey) {
		return Issued{}, ErrConfig
	}
	if err != nil {
		return Issued{}, err
	}
	encrypted, err := s.box.Seal(secret)
	if err != nil {
		return Issued{}, err
	}
	k := Key{TenantID: tid, AppID: appID, Binding: binding, AccessKey: ak, Name: name, OAuth: config.OAuth, JSSDK: config.JSSDK,
		CallbackURL: config.CallbackURL, Origins: origins, ExpiresAt: config.ExpiresAt, CreatedAt: now, secret: encrypted}
	if err := s.repo.Insert(ctx, &k, operator); err != nil {
		return Issued{}, err
	}
	return Issued{ID: k.ID, AccessKey: ak, ServerPublic: public}, nil
}

func validCallback(raw string) bool {
	if Origin(raw, false) == "" || strings.ContainsAny(raw, "?*") {
		return false
	}
	return true
}

var dnsHost = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

// Origin canonicalizes only the HTTPS source used to check permissions. The URL to sign is not rewritten.
func Origin(raw string, originOnly bool) string {
	if len(raw) > 2048 || strings.ContainsAny(raw, "#\\ \r\n\t") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil {
		return ""
	}
	if originOnly && (u.EscapedPath() != "" && u.EscapedPath() != "/" || u.RawQuery != "" || u.ForceQuery) {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if len(host) > 253 || !dnsHost.MatchString(host) {
		return ""
	}
	port := u.Port()
	if port == "" && !strings.EqualFold(u.Host, host) {
		return ""
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return ""
		}
		if n != 443 {
			host += ":" + port
		}
	}
	return "https://" + host
}

func (s *Service) List(ctx context.Context, tid, appID string) ([]Key, error) {
	return s.repo.List(ctx, tid, appID)
}

func (s *Service) Revoke(ctx context.Context, tid, appID, operator, id string) error {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
		return ErrNotFound
	}
	return s.repo.Revoke(ctx, tid, appID, operator, id, time.Now().UTC())
}

func (s *Service) Active(ctx context.Context, rawKey string) (Key, error) {
	k, err := s.repo.Find(ctx, rawKey)
	if errors.Is(err, ErrNotFound) {
		return Key{}, ErrClient
	}
	if err == nil && (k.RevokedAt != nil || k.ExpiresAt != nil && !time.Now().Before(*k.ExpiresAt)) {
		return Key{}, ErrClient
	}
	return k, err
}
