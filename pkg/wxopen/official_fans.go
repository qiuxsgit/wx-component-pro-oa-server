package wxopen

import (
	"context"
	"errors"
	"net/url"
	"strconv"
)

type FanPage struct {
	Total *int `json:"total"`
	Count *int `json:"count"`
	Data  struct {
		OpenIDs []string `json:"openid"`
	} `json:"data"`
	Next string `json:"next_openid"`
}

type FanProfile struct {
	OpenID    string       `json:"openid"`
	UnionID   string       `json:"unionid"`
	Subscribe *int         `json:"subscribe"`
	Followed  int64        `json:"subscribe_time"`
	Scene     string       `json:"subscribe_scene"`
	Remark    string       `json:"remark"`
	Tags      []OfficialID `json:"tagid_list"`
}

func (c *Client) FanPage(ctx context.Context, token, cursor string) (FanPage, error) {
	var p FanPage
	q := url.Values{"access_token": {token}}
	if cursor != "" {
		q.Set("next_openid", cursor)
	}
	err := c.GetJSON(ctx, "/cgi-bin/user/get", q, &p)
	if err == nil && (p.Total == nil || p.Count == nil || *p.Count != len(p.Data.OpenIDs) || *p.Count > 10000) {
		err = errors.New("微信关注名单不完整")
	}
	return p, err
}

func (c *Client) FanProfile(ctx context.Context, token, id string) (FanProfile, error) {
	p, err := c.fanProfile(ctx, token, id)
	if err == nil && p.OpenID != id {
		return p, errors.New("微信未确认关注状态")
	}
	return p, err
}

// FanUnionID allows WeChat to omit the OpenID when the user is not subscribed.
func (c *Client) FanUnionID(ctx context.Context, token, id string) (string, error) {
	p, err := c.fanProfile(ctx, token, id)
	if err != nil || *p.Subscribe == 0 {
		return "", err
	}
	if p.OpenID != id {
		return "", errors.New("微信用户不匹配")
	}
	return p.UnionID, nil
}

func (c *Client) fanProfile(ctx context.Context, token, id string) (FanProfile, error) {
	var p FanProfile
	err := c.GetJSON(ctx, "/cgi-bin/user/info", url.Values{"access_token": {token}, "openid": {id}, "lang": {"zh_CN"}}, &p)
	if err == nil && (p.Subscribe == nil || (*p.Subscribe != 0 && *p.Subscribe != 1)) {
		err = errors.New("微信未确认关注状态")
	}
	return p, err
}

func (c *Client) FanProfiles(ctx context.Context, token string, ids []string) ([]FanProfile, error) {
	var out struct {
		Users []FanProfile `json:"user_info_list"`
	}
	users := make([]map[string]string, len(ids))
	for i, id := range ids {
		users[i] = map[string]string{"openid": id, "lang": "zh_CN"}
	}
	err := c.officialJSON(ctx, token, "user/info/batchget", map[string]any{"user_list": users}, &out)
	if err == nil && len(out.Users) != len(ids) {
		err = errors.New("微信批量资料不完整")
	}
	return out.Users, err
}

func (c *Client) FanRemark(ctx context.Context, token, id, remark string) error {
	return c.officialWrite(ctx, token, "user/info/updateremark", map[string]string{"openid": id, "remark": remark})
}

func (c *Client) CreateFanTag(ctx context.Context, token, name string) (string, error) {
	var result struct {
		Tag MenuTag `json:"tag"`
	}
	err := c.officialJSON(ctx, token, "tags/create", map[string]any{"tag": map[string]string{"name": name}}, &result)
	if err == nil && result.Tag.ID == "" {
		err = errors.New("微信未返回标签 ID")
	}
	return string(result.Tag.ID), err
}

func (c *Client) ChangeFanTag(ctx context.Context, token, id, name string) error {
	n, err := strconv.Atoi(id)
	if err != nil {
		return err
	}
	tag := map[string]any{"id": n}
	action := "delete"
	if name != "" {
		action = "update"
		tag["name"] = name
	}
	return c.officialWrite(ctx, token, "tags/"+action, map[string]any{"tag": tag})
}

func (c *Client) TagFans(ctx context.Context, token, id string, ids []string, add bool) error {
	n, err := strconv.Atoi(id)
	if err != nil {
		return err
	}
	method := "batchtagging"
	if !add {
		method = "batchuntagging"
	}
	return c.officialWrite(ctx, token, "tags/members/"+method, map[string]any{"openid_list": ids, "tagid": n})
}
