// Package filestorage requests scoped, short-lived access from the provider.
package filestorage

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

var (
	ErrNotConfigured = errors.New("文件存储尚未配置")
	ErrOrigin        = errors.New("文件存储来源已变更，请联系管理员核对原存储配置")
	ErrInvalid       = errors.New("请检查图片格式、大小和上传凭证后重试")
)

type Client struct {
	remote *provider.Client
	http   *http.Client
}

func New(remote *provider.Client) *Client {
	return &Client{remote: remote, http: &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type Request struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

type Receipt struct {
	Ticket string `json:"ticket"`
	Key    string `json:"key"`
}

type Form struct {
	URL       string            `json:"url"`
	Ticket    string            `json:"ticket"`
	Provider  string            `json:"provider"`
	Fields    map[string]string `json:"fields"`
	ExpiresAt int64             `json:"expires_at"`
}

type File struct {
	ID          string `json:"id"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

type request struct {
	TenantID string `json:"tenant_id"`
	AppID    string `json:"appid"`
	Binding  string `json:"binding"`
	Actor    string `json:"actor_id"`
	Use      string `json:"use"`
	FileID   int64  `json:"file_id,string,omitempty"`
	*Request
	*Receipt
}

type response struct {
	Form
	File
	Error string `json:"error"`
}

func (c *Client) call(ctx context.Context, in request) (response, error) {
	var out response
	if c == nil {
		return out, ErrNotConfigured
	}
	a := provider.Current(ctx)
	in.TenantID, in.AppID, in.Binding, in.Actor = strconv.FormatInt(a.TenantID, 10), a.AppID, a.Binding, strconv.FormatInt(a.UserID, 10)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := c.remote.Call(ctx, "storage", in, &out); err != nil {
		if errors.Is(err, provider.ErrForbidden) {
			return out, err
		}
		return out, ErrObjectUnavailable
	}
	switch out.Error {
	case "":
		return out, nil
	case "not_configured":
		return out, ErrNotConfigured
	case "origin":
		return out, ErrOrigin
	case "invalid":
		return out, ErrInvalid
	default:
		return out, ErrObjectUnavailable
	}
}

func (c *Client) Prepare(ctx context.Context, req Request) (Form, error) {
	out, err := c.call(ctx, request{Use: "prepare", Request: &req})
	if err == nil && (out.Ticket == "" || out.URL == "") {
		return Form{}, ErrObjectUnavailable
	}
	return out.Form, err
}

func (c *Client) Confirm(ctx context.Context, receipt Receipt) (File, error) {
	out, err := c.call(ctx, request{Use: "confirm", Receipt: &receipt})
	return out.File, err
}
