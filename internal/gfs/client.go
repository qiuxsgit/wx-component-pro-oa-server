// Package gfs accesses file storage using temporary provider-issued policies.
package gfs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

var (
	ErrNotConfigured = errors.New("请先完成系统设置中的 GFS 配置")
	ErrUnavailable   = errors.New("GFS 暂时无法读取图片，请稍后重试")
)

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

func (c *Client) get(ctx context.Context, endpoint string, data any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ErrUnavailable
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return ErrUnavailable // exclude signed URLs from errors and logs
	}
	defer resp.Body.Close() //nolint:errcheck // read-only response
	var body struct {
		Code *int `json:"code"`
		Data any  `json:"data"`
	}
	body.Data = data
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&body) != nil || body.Code == nil {
		return ErrUnavailable
	}

	if *body.Code != 0 {
		return ErrUnavailable
	}
	return nil
}
