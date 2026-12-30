package wxopen

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const templatePath = "/wxaapi/newtmpl/"

type SubscribeList[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}

type SubscribeCategory struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type PublicTemplate struct {
	TID        string `json:"tid"`
	Title      string `json:"title"`
	Type       int    `json:"type"`
	CategoryID int    `json:"category_id"`
}

type TemplateKeyword struct {
	KID     int    `json:"kid"`
	Name    string `json:"name"`
	Rule    string `json:"rule"`
	Example string `json:"example"`
}

type SubscribeTemplate struct {
	TemplateID string              `json:"template_id"`
	Title      string              `json:"title"`
	Content    string              `json:"content"`
	Example    string              `json:"example"`
	Type       int                 `json:"type"`
	Enums      map[string][]string `json:"enums,omitempty"`
}

type MessageValue struct {
	Value string `json:"value"`
}

var ErrSubscribeResponse = errors.New("无法确认微信通知接口响应")

// 只对通知禁用跳转，防止 307/308 重新提交。上层只接收微信错误码。
func (c *Client) subscribeRequest(ctx context.Context, path, token string, q url.Values, body, out any) error {
	hc := *c.hc
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client := Client{baseURL: c.baseURL, hc: &hc}
	q.Set("access_token", token)
	var err error
	if body == nil {
		err = client.GetJSON(ctx, path, q, out)
	} else {
		err = client.PostJSON(ctx, path, q, body, out)
	}
	var api *APIError
	if errors.As(err, &api) {
		return &APIError{ErrCode: api.ErrCode}
	}
	if err != nil {
		return ErrSubscribeResponse
	}
	return nil
}

func subscribeRead[T any](ctx context.Context, c *Client, path, token string, q url.Values) (SubscribeList[T], error) {
	var out struct {
		ErrCode *int `json:"errcode"`
		Count   *int `json:"count"`
		Data    []T  `json:"data"`
	}
	if err := c.subscribeRequest(ctx, templatePath+path, token, q, nil, &out); err != nil {
		return SubscribeList[T]{}, err
	}
	if out.ErrCode == nil || *out.ErrCode != 0 || out.Data == nil {
		return SubscribeList[T]{}, ErrSubscribeResponse
	}
	total := len(out.Data)
	if out.Count != nil {
		total = *out.Count
	}
	return SubscribeList[T]{out.Data, total}, nil
}

func (c *Client) SubscribeCategories(ctx context.Context, token string) (SubscribeList[SubscribeCategory], error) {
	return subscribeRead[SubscribeCategory](ctx, c, "getcategory", token, url.Values{})
}

func (c *Client) TemplateKeywords(ctx context.Context, token, tid string) (SubscribeList[TemplateKeyword], error) {
	return subscribeRead[TemplateKeyword](ctx, c, "getpubtemplatekeywords", token, url.Values{"tid": {tid}})
}

func (c *Client) PublicTemplates(ctx context.Context, token string, category, start, limit int) (SubscribeList[PublicTemplate], error) {
	// 微信文档中的 categoryId 为数字，示例使用数字字符串。
	type title struct {
		TID        json.Number `json:"tid"`
		Title      string      `json:"title"`
		Type       int         `json:"type"`
		CategoryID json.Number `json:"categoryId"`
	}
	list, err := subscribeRead[title](ctx, c, "getpubtemplatetitles", token, url.Values{"ids": {strconv.Itoa(category)}, "start": {strconv.Itoa(start)}, "limit": {strconv.Itoa(limit)}})
	if err != nil {
		return SubscribeList[PublicTemplate]{}, err
	}
	out := SubscribeList[PublicTemplate]{make([]PublicTemplate, len(list.Items)), list.Total}
	for i, t := range list.Items {
		id, e := strconv.Atoi(t.CategoryID.String())
		if e != nil || t.TID == "" {
			return SubscribeList[PublicTemplate]{}, ErrSubscribeResponse
		}
		out.Items[i] = PublicTemplate{t.TID.String(), t.Title, t.Type, id}
	}
	return out, nil
}

func (c *Client) SubscribeTemplates(ctx context.Context, token string) (SubscribeList[SubscribeTemplate], error) {
	type template struct {
		ID      string `json:"priTmplId"`
		Title   string `json:"title"`
		Content string `json:"content"`
		Example string `json:"example"`
		Type    int    `json:"type"`
		Enums   []struct {
			Code   string   `json:"keywordCode"`
			Values []string `json:"enumValueList"`
		} `json:"keywordEnumValueList"`
	}
	list, err := subscribeRead[template](ctx, c, "gettemplate", token, url.Values{})
	if err != nil {
		return SubscribeList[SubscribeTemplate]{}, err
	}
	out := SubscribeList[SubscribeTemplate]{make([]SubscribeTemplate, len(list.Items)), list.Total}
	for i, t := range list.Items {
		if strings.TrimSpace(t.ID) == "" {
			return SubscribeList[SubscribeTemplate]{}, ErrSubscribeResponse
		}
		enums := make(map[string][]string, len(t.Enums))
		for _, e := range t.Enums {
			if len(e.Values) > 0 {
				enums[e.Code] = e.Values
			}
		}
		out.Items[i] = SubscribeTemplate{t.ID, t.Title, t.Content, t.Example, t.Type, enums}
	}
	return out, nil
}

func (c *Client) subscribeWrite(ctx context.Context, path, token string, body any) (string, error) {
	var out struct {
		ErrCode *int   `json:"errcode"`
		ID      string `json:"priTmplId"`
	}
	if err := c.subscribeRequest(ctx, path, token, url.Values{}, body, &out); err != nil {
		return "", err
	}
	if out.ErrCode == nil || *out.ErrCode != 0 {
		return "", ErrSubscribeResponse
	}
	return out.ID, nil
}

func (c *Client) AddSubscribeTemplate(ctx context.Context, token, tid string, kids []int, scene string) (string, error) {
	body := struct {
		TID   string `json:"tid"`
		Kids  []int  `json:"kidList"`
		Scene string `json:"sceneDesc"`
	}{tid, kids, scene}
	id, err := c.subscribeWrite(ctx, templatePath+"addtemplate", token, body)
	if err == nil && strings.TrimSpace(id) == "" {
		return "", ErrSubscribeResponse
	}
	return id, err
}

func (c *Client) DeleteSubscribeTemplate(ctx context.Context, token, id string) error {
	_, err := c.subscribeWrite(ctx, templatePath+"deltemplate", token, map[string]string{"priTmplId": id})
	return err
}

type TraditionalTemplate struct {
	TemplateID string `json:"template_id"`
	Title      string `json:"title"`
	Content    string `json:"content"`
	Example    string `json:"example"`
	Primary    string `json:"primary_industry"`
	Deputy     string `json:"deputy_industry"`
}

func (c *Client) TraditionalTemplates(ctx context.Context, token string) (SubscribeList[TraditionalTemplate], error) {
	var res struct {
		Templates []TraditionalTemplate `json:"template_list"`
	}
	var list SubscribeList[TraditionalTemplate]
	if err := c.subscribeRequest(ctx, "/cgi-bin/template/get_all_private_template", token, url.Values{}, nil, &res); err != nil {
		return list, err
	}
	if res.Templates == nil {
		return list, ErrSubscribeResponse
	}
	for _, t := range res.Templates {
		if t.TemplateID == "" {
			return list, ErrSubscribeResponse
		}
	}
	return SubscribeList[TraditionalTemplate]{res.Templates, len(res.Templates)}, nil
}

type AddTemplate struct {
	ShortID string   `json:"template_id_short"`
	Names   []string `json:"keyword_name_list,omitempty"`
}

func (c *Client) AddTraditionalTemplate(ctx context.Context, token string, in AddTemplate) (string, error) {
	var out struct {
		ErrCode *int   `json:"errcode"`
		ID      string `json:"template_id"`
	}
	if err := c.subscribeRequest(ctx, "/cgi-bin/template/api_add_template", token, url.Values{}, in, &out); err != nil {
		return "", err
	}
	if out.ErrCode == nil || *out.ErrCode != 0 || out.ID == "" {
		return "", ErrSubscribeResponse
	}
	return out.ID, nil
}

func (c *Client) DeleteTraditionalTemplate(ctx context.Context, token, id string) error {
	_, err := c.subscribeWrite(ctx, "/cgi-bin/template/del_private_template", token, map[string]string{"template_id": id})
	return err
}

type MiniProgramTarget struct {
	AppID    string `json:"appid"`
	PagePath string `json:"pagepath"`
}
type Notification struct {
	ToUser      string                  `json:"touser"`
	TemplateID  string                  `json:"template_id"`
	Data        map[string]MessageValue `json:"data"`
	URL         string                  `json:"url,omitempty"`
	MiniProgram *MiniProgramTarget      `json:"miniprogram,omitempty"`
}

func (c *Client) SendNotification(ctx context.Context, token string, msg Notification, subscribe bool) (string, error) {
	path := "/cgi-bin/message/template/send"
	var body any = msg
	if subscribe {
		path = "/cgi-bin/message/subscribe/bizsend"
		page := msg.URL
		msg.URL = ""
		body = struct {
			Notification
			Page string `json:"page,omitempty"`
		}{msg, page}
	}
	var out struct {
		ErrCode *int        `json:"errcode"`
		MsgID   json.Number `json:"msgid"`
	}
	if err := c.subscribeRequest(ctx, path, token, url.Values{}, body, &out); err != nil {
		return "", err
	}
	if out.ErrCode == nil || *out.ErrCode != 0 {
		return "", ErrSubscribeResponse
	}
	return out.MsgID.String(), nil
}
