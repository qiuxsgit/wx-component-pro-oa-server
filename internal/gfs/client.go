// Package gfs accesses file storage using temporary provider-issued policies.
package gfs

import (
	"context"
	"errors"
	"net/http"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

var ErrNotConfigured = errors.New("请先完成系统设置中的 GFS 配置")

// FromProvider obtains short-lived storage policies instead of sharing GFS secrets.
func FromProvider(ctx context.Context, p *provider.Client) (*Client, error) {
	var out struct{ Origin string }
	if err := p.Call(ctx, "storage", struct{}{}, &out); err != nil || out.Origin == "" {
		return nil, ErrNotConfigured
	}
	return &Client{remote: p, origin: out.Origin, http: storageHTTP()}, nil
}

type Client struct {
	remote *provider.Client
	origin string

	http *http.Client
}

func storageHTTP() *http.Client {
	return &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c *Client) Origin() string { return c.origin }

type PolicyData struct {
	AppID     string `json:"appId"`
	Policy    string `json:"policy"`
	Signature string `json:"signature"`
	Timestamp int64  `json:"timestamp"`
	Expire    int    `json:"expire"`
	Nonce     string `json:"nonce"`
}

type UploadResponse struct {
	GFSHost    string     `json:"gfsHost"`
	PolicyData PolicyData `json:"policyData"`
}
