package wxopen

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
)

type MassInput struct {
	MediaID, ClientID, TagID string
	All, AllowReprint        bool
	OpenIDs                  []string
}

type MassTicket struct {
	MsgID  OfficialID `json:"msg_id"`
	DataID OfficialID `json:"msg_data_id"`
}

func (c *Client) SendMass(ctx context.Context, token string, in MassInput) (MassTicket, error) {
	var ticket MassTicket
	path := "message/mass/sendall"
	body := map[string]any{"clientmsgid": in.ClientID, "msgtype": "mpnews", "mpnews": map[string]string{"media_id": in.MediaID}, "send_ignore_reprint": 0}
	if in.AllowReprint {
		body["send_ignore_reprint"] = 1
	}
	switch {
	case in.All && in.TagID == "" && len(in.OpenIDs) == 0:
		body["filter"] = map[string]bool{"is_to_all": true}
	case !in.All && in.TagID != "" && len(in.OpenIDs) == 0:
		tag, err := strconv.ParseUint(in.TagID, 10, 32)
		if err != nil || tag == 0 {
			return ticket, errors.New("无效的微信标签")
		}
		body["filter"] = map[string]any{"is_to_all": false, "tag_id": tag}
	case !in.All && in.TagID == "" && len(in.OpenIDs) >= 2 && len(in.OpenIDs) <= 10000:
		path = "message/mass/send"
		body["touser"] = in.OpenIDs
	default:
		return ticket, errors.New("群发范围不正确")
	}
	err := c.officialJSON(ctx, token, path, body, &ticket)
	return ticket, err
}

func (c *Client) MassStatus(ctx context.Context, token, msgID string) (string, error) {
	var status struct {
		Status string     `json:"msg_status"`
		ID     OfficialID `json:"msg_id"`
	}
	err := c.officialJSON(ctx, token, "message/mass/get", map[string]string{"msg_id": msgID}, &status)
	if err == nil && status.ID != "" && string(status.ID) != msgID {
		return "", errors.New("微信任务不匹配")
	}
	return status.Status, err
}

func (c *Client) Preview(ctx context.Context, token, media, openid, name string) error {
	data := map[string]any{"msgtype": "mpnews", "mpnews": map[string]string{"media_id": media}}
	if openid != "" {
		data["touser"] = openid
	} else {
		data["towxname"] = name
	}
	return c.officialWrite(ctx, token, "message/mass/preview", data)
}

func (c *Client) MassSpeed(ctx context.Context, token string, speed *int) (*int, error) {
	if speed != nil {
		if err := c.officialWrite(ctx, token, "message/mass/speed/set", map[string]int{"speed": *speed}); err != nil {
			return nil, err
		}
	}
	var out struct {
		Speed *int `json:"speed"`
	}
	err := c.officialJSON(ctx, token, "message/mass/speed/get", struct{}{}, &out)
	return out.Speed, err
}

func (c *Client) DeleteNews(ctx context.Context, token, article, msg string, index int) error {
	if msg != "" {
		return c.officialWrite(ctx, token, "message/mass/delete", map[string]any{"msg_id": json.Number(msg), "article_idx": index})
	}
	return c.officialWrite(ctx, token, "freepublish/delete", map[string]any{"article_id": article, "index": index})
}
