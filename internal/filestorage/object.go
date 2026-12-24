package filestorage

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
)

var ErrObjectUnavailable = errors.New("文件服务暂时无法上传或读取图片，请稍后重试")

func (c *Client) readURL(ctx context.Context, fileID int64, use string) (string, error) {
	signed, err := c.call(ctx, request{Use: use, FileID: fileID})
	if err != nil {
		return "", err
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

func (c *Client) FetchURL(ctx context.Context, fileID int64) (string, error) {
	return c.readURL(ctx, fileID, "fetch")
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
