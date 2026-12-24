package gfs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

var ErrObjectUnavailable = errors.New("文件服务暂时无法上传或读取图片，请稍后重试")

func (c *Client) draftRequest(ctx context.Context) map[string]string {
	a := provider.Current(ctx)
	return map[string]string{"tenant_id": strconv.FormatInt(a.TenantID, 10), "appid": a.AppID, "binding": a.Binding, "Origin": c.origin}
}

// UploadObject saves bytes using the same signed multipart protocol as a browser upload.
func (c *Client) UploadObject(ctx context.Context, savePath, name string, data []byte) (int64, error) {
	in := c.draftRequest(ctx)
	in["Path"] = savePath
	var policy UploadResponse
	if err := c.remote.Call(ctx, "storage", in, &policy); err != nil {
		return 0, ErrObjectUnavailable
	}
	p := policy.PolicyData
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	fields := map[string]string{
		"appId": p.AppID, "policy": p.Policy, "signature": p.Signature, "nonce": p.Nonce,
		"timestamp": strconv.FormatInt(p.Timestamp, 10), "expire": strconv.Itoa(p.Expire),
	}
	for key, value := range fields {
		if err := form.WriteField(key, value); err != nil {
			return 0, err
		}
	}
	file, err := form.CreateFormFile("file", name)
	if err != nil {
		return 0, err
	}
	if _, err := file.Write(data); err != nil {
		return 0, err
	}
	if err := form.Close(); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, policy.GFSHost+"/v1/upload", &body)
	if err != nil {
		return 0, ErrObjectUnavailable
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	client := *c.http
	client.Timeout = 30 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		return 0, ErrObjectUnavailable
	}
	defer resp.Body.Close() //nolint:errcheck // read-only response
	var reply struct {
		Code *int `json:"code"`
		Data struct {
			ID json.Number `json:"val"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&reply) != nil ||
		reply.Code == nil || *reply.Code != 0 {
		return 0, ErrObjectUnavailable
	}
	id, err := reply.Data.ID.Int64()
	if err != nil || id <= 0 {
		return 0, ErrObjectUnavailable
	}
	return id, nil
}

func (c *Client) readURL(ctx context.Context, fileID int64, use string) (string, error) {
	in := c.draftRequest(ctx)
	in["FileID"], in["Use"] = strconv.FormatInt(fileID, 10), use
	var signed struct{ URL string }
	err := c.remote.Call(ctx, "storage", in, &signed)
	if err != nil {
		return "", ErrObjectUnavailable
	}
	object, err := url.Parse(signed.URL)
	if err != nil || object.Host == "" || object.User != nil {
		return "", ErrObjectUnavailable
	}
	local := object.Scheme == "http" && net.ParseIP(object.Hostname()).IsLoopback()
	if object.Scheme != "https" && !local {
		return "", ErrObjectUnavailable
	}
	return signed.URL, nil
}

func (c *Client) PreviewURL(ctx context.Context, fileID int64) (string, error) {
	return c.readURL(ctx, fileID, "preview")
}

// ReadObject is only used when uploading an unmapped asset to WeChat.
func (c *Client) ReadObject(ctx context.Context, fileID, maxBytes int64) ([]byte, error) {
	address, err := c.readURL(ctx, fileID, "wechat")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, ErrObjectUnavailable
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, ErrObjectUnavailable
	}
	defer resp.Body.Close() //nolint:errcheck // read-only response
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxBytes {
		return nil, ErrObjectUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(data) == 0 || int64(len(data)) > maxBytes {
		return nil, ErrObjectUnavailable
	}
	return data, nil
}
