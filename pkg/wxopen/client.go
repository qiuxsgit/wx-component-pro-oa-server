package wxopen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// defaultBaseURL 是微信开放平台的接口根地址。测试通过 WithBaseURL 指向 httptest。
const defaultBaseURL = "https://api.weixin.qq.com"

// maxRespBytes 限制单次响应读取量，防止异常响应撑爆内存。
const maxRespBytes = 4 << 20

// Client 是微信接口的裸客户端：不持有任何 token，token 由调用方作为参数传入。
// 这样"签发 token"本身也能用它，避免 token 与客户端互相依赖。
type Client struct {
	baseURL string
	hc      *http.Client
}

// Option 配置 Client。
type Option func(*Client)

// WithBaseURL 覆盖接口根地址（测试用）。
func WithBaseURL(u string) Option {
	return func(c *Client) { c.baseURL = u }
}

// WithHTTPClient 覆盖底层 http.Client（超时、代理等）。
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) { c.hc = hc }
}

// NewClient 构造客户端。默认 10 秒超时——微信接口偶发慢，但下游调用方可能不缓存也不重试，
// 拖太久等同于故障，宁可快速失败。
func NewClient(opts ...Option) *Client {
	c := &Client{
		baseURL: defaultBaseURL,
		hc:      &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// PostJSON 以 JSON 体 POST，并把响应解进 out。
func (c *Client) PostJSON(ctx context.Context, path string, query url.Values, reqBody, out any) error {
	var body io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("wxopen.PostJSON(%s) 编码请求体: %w", path, err)
		}
		body = bytes.NewReader(b)
	}
	return c.do(ctx, http.MethodPost, path, query, body, "application/json", out)
}

// GetJSON 以 GET 请求并把响应解进 out。
func (c *Client) GetJSON(ctx context.Context, path string, query url.Values, out any) error {
	return c.do(ctx, http.MethodGet, path, query, nil, "", out)
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body io.Reader, contentType string, out any) error {
	u := c.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return fmt.Errorf("wxopen.do(%s %s) 构造请求: %w", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		// URL 查询参数含凭据，只保留底层错误。
		var uerr *url.Error
		if errors.As(err, &uerr) {
			return fmt.Errorf("wxopen.do(%s %s): %w", method, path, uerr.Err)
		}
		return fmt.Errorf("wxopen.do(%s %s): %w", method, path, err)
	}
	defer resp.Body.Close() //nolint:errcheck // 只读响应体，关闭失败无后续影响

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes))
	if err != nil {
		return fmt.Errorf("wxopen.do(%s %s) 读取响应: %w", method, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("wxopen.do(%s %s): HTTP %d", method, path, resp.StatusCode)
	}

	// 微信的错误响应 HTTP 状态仍是 200，错误码在 JSON 体里，必须先探一层。
	var probe struct {
		ErrCode int             `json:"errcode"`
		ErrMsg  json.RawMessage `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &probe); err == nil && probe.ErrCode != 0 {
		// 同一 clientmsgid 的重复请求会携带原任务号，供调用方查单。
		if ticket, ok := out.(*MassTicket); ok && probe.ErrCode == 45065 {
			if json.Unmarshal(raw, ticket) == nil && ticket.MsgID != "" {
				return nil
			}
		}
		apiErr := &APIError{ErrCode: probe.ErrCode}
		// errmsg 格式异常时，仍保留有效的微信错误码。
		_ = json.Unmarshal(probe.ErrMsg, &apiErr.ErrMsg)
		return redactAPIError(apiErr, query.Get("access_token"))
	}

	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("wxopen.do(%s %s) 解析响应: %w", method, path, err)
		}
	}
	return nil
}
