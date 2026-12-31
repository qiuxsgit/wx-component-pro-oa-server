package wxopen

import (
	"context"
	"errors"
)

// MiniLink 仅保留工作台展示所需字段。微信在部分状态下不返回 AppID。
type MiniLink struct {
	AppID     string `json:"appid,omitempty"`
	Username  string `json:"username,omitempty"`
	Nickname  string `json:"nickname,omitempty"`
	HeadImage string `json:"headimg_url,omitempty"`
	Status    int    `json:"status"`
	Selected  *int   `json:"selected,omitempty"`
	Released  *int   `json:"released,omitempty"`
}

func (c *Client) MiniLinks(ctx context.Context, token string) ([]MiniLink, error) {
	var out struct {
		Open struct {
			Items []MiniLink `json:"items"`
		} `json:"wxopens"`
	}
	if err := c.officialJSON(ctx, token, "wxopen/wxamplinkget", nil, &out); err != nil {
		return nil, err
	}
	if out.Open.Items == nil {
		return nil, errors.New("微信未返回关联小程序列表")
	}
	return out.Open.Items, nil
}

func (c *Client) LinkMiniProgram(ctx context.Context, token, appID string, notify, show bool) error {
	flag := func(on bool) int {
		if on {
			return 1
		}
		return 0
	}
	return c.officialWrite(ctx, token, "wxopen/wxamplink", map[string]any{"appid": appID, "notify_users": flag(notify), "show_profile": flag(show)})
}

func (c *Client) UnlinkMiniProgram(ctx context.Context, token, appID string) error {
	return c.officialWrite(ctx, token, "wxopen/wxampunlink", map[string]string{"appid": appID})
}
