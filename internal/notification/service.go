// Package notification 执行认证服务号的订阅通知和模板消息。
package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/httpx"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

type Service struct {
	WX     *wxopen.Client
	Tokens interface {
		Token(context.Context, string) (string, error)
		Invalidate(context.Context, string) error
	}
}

type Request struct {
	Kind            string          `json:"kind"`
	Action          string          `json:"action"`
	TargetOwnership string          `json:"target_ownership,omitempty"`
	Payload         json.RawMessage `json:"payload"`
}

type Receipt struct {
	Accepted bool   `json:"accepted"`
	MsgID    string `json:"msgid,omitempty"`
}

type Result struct {
	Data       any
	TemplateID string
}

var (
	errInput   = errors.New("请检查通知参数、模板和跳转配置")
	errUnknown = errors.New("微信处理结果未知，请先核实，避免重复提交")
	id         = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	publicID   = regexp.MustCompile(`^[1-9][0-9]*$`)
	field      = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)
)

// AuditTemplateID 保留执行前撤权等失败操作的模板 ID。
func (in Request) AuditTemplateID(out Result) string {
	if out.TemplateID != "" || (in.Action != "delete" && in.Action != "send") {
		return out.TemplateID
	}
	var v struct {
		ID string `json:"template_id"`
	}
	if json.Unmarshal(in.Payload, &v) == nil && id.MatchString(v.ID) {
		return v.ID
	}
	return ""
}

func Failure(err error) (int, string, int) {
	var api *wxopen.APIError
	switch {
	case errors.Is(err, errInput):
		return 40000, errInput.Error(), 0
	case errors.Is(err, errUnknown):
		return httpx.SubMessageResultUnknown, errUnknown.Error(), 0
	case errors.Is(err, provider.ErrSession):
		return 40101, "请重新登录", 0
	case errors.Is(err, provider.ErrForbidden):
		return 40301, "请核对认证服务号、微信权限集、账号归属和操作权限", 0
	case errors.As(err, &api):
		hint := "请核对通知开通状态、模板、参数和小程序关联"
		switch api.ErrCode {
		case 43101:
			hint = "用户未订阅或订阅次数已用尽"
		case 45009, 45011:
			hint = "微信接口已限频，请稍后再试"
		case 40003, 43004:
			hint = "请核对收件人是否属于并关注当前服务号"
		case 40037:
			hint = "请核对当前账号的模板 ID"
		case 47003:
			hint = "请核对模板字段和内容格式"
		}
		return 40005, fmt.Sprintf("微信拒绝请求（%d），%s", api.ErrCode, hint), api.ErrCode
	default:
		return 50200, "通知服务暂不可用，请稍后重试", 0
	}
}

func allowed(a provider.Access, kind string) bool {
	if !a.Verified || !a.ServiceAccount {
		return false
	}
	switch kind {
	case "oa_subscribe":
		return slices.Contains(a.FuncIDs, 89)
	case "oa_template":
		return slices.Contains(a.FuncIDs, 7) || slices.Contains(a.FuncIDs, 100) || slices.Contains(a.FuncIDs, 101)
	}
	return false
}

// Run 在取令牌前核实调用来源，并在每次实际调用前重新核验当前授权和目标。
func (s Service) Run(ctx context.Context, client *provider.Client, g provider.MessageGrant, in Request) (Result, error) {
	g.Kind, g.Action, g.TargetOwnership = in.Kind, in.Action, in.TargetOwnership
	if in.Action == "send" {
		var msg wxopen.Notification
		if !decode(in.Payload, &msg) || !validMessage(msg, in.TargetOwnership) {
			return Result{}, errInput
		}
		if msg.MiniProgram != nil {
			g.TargetAppID = msg.MiniProgram.AppID
		}
	} else if in.TargetOwnership != "" {
		return Result{}, errInput
	}
	a, targets, err := client.MessageAccess(ctx, g)
	if err != nil {
		return Result{}, err
	}
	if !allowed(a, in.Kind) {
		return Result{}, provider.ErrForbidden
	}
	if in.Action == "targets" {
		if !decode(in.Payload, &struct{}{}) {
			return Result{}, errInput
		}
		return Result{Data: wxopen.SubscribeList[provider.MessageTarget]{Items: targets, Total: len(targets)}}, nil
	}
	return s.Execute(provider.WithAccess(ctx, a), in, func() error {
		latest, _, err := client.MessageAccess(ctx, g)
		if err != nil {
			return err
		}
		if !allowed(latest, in.Kind) {
			return provider.ErrForbidden
		}
		return nil
	})
}

func decode(raw []byte, v any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return json.Valid(raw) && string(bytes.TrimSpace(raw)) != "null" && d.Decode(v) == nil
}

func validMessage(msg wxopen.Notification, ownership string) bool {
	if !id.MatchString(msg.ToUser) || !id.MatchString(msg.TemplateID) || len(msg.Data) == 0 {
		return false
	}
	for k, v := range msg.Data {
		if !field.MatchString(k) || strings.TrimSpace(v.Value) == "" {
			return false
		}
	}
	if mp := msg.MiniProgram; mp != nil {
		if msg.URL != "" || ownership == "" || !id.MatchString(mp.AppID) {
			return false
		}
		u, err := url.Parse(mp.PagePath)
		if err != nil || u.IsAbs() || u.Host != "" || u.Fragment != "" || strings.ContainsAny(u.Path, ":\\ \r\n\t") {
			return false
		}
		for _, part := range strings.Split(strings.TrimPrefix(u.Path, "/"), "/") {
			if part == "" || part == "." || part == ".." {
				return false
			}
		}
		return true
	}
	if ownership != "" {
		return false
	}
	if msg.URL == "" {
		return true
	}
	u, err := url.Parse(msg.URL)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(msg.URL, " \\")
}

func (s Service) Execute(ctx context.Context, in Request, check func() error) (Result, error) {
	a := provider.Current(ctx)
	if check == nil || !allowed(a, in.Kind) {
		return Result{}, provider.ErrForbidden
	}
	write := in.Action == "send" || in.Action == "add" || in.Action == "delete"
	for attempt := 0; ; attempt++ {
		token, err := s.Tokens.Token(ctx, a.AppID)
		if err != nil {
			return Result{}, err
		}
		if err := check(); err != nil {
			return Result{}, err
		}
		out, err := s.call(ctx, in, token)
		if attempt == 0 && wxopen.IsTokenInvalid(err) {
			if err := s.Tokens.Invalidate(ctx, a.AppID); err != nil {
				return out, err
			}
			continue
		}
		if write && errors.Is(err, wxopen.ErrSubscribeResponse) {
			return out, errUnknown
		}
		return out, err
	}
}

func (s Service) call(ctx context.Context, in Request, token string) (Result, error) {
	var out Result
	var err error
	sub := in.Kind == "oa_subscribe"
	switch in.Action {
	case "templates":
		if !decode(in.Payload, &struct{}{}) {
			return out, errInput
		}
		if sub {
			out.Data, err = s.WX.SubscribeTemplates(ctx, token)
		} else {
			out.Data, err = s.WX.TraditionalTemplates(ctx, token)
		}
	case "categories":
		if !sub || !decode(in.Payload, &struct{}{}) {
			return out, errInput
		}
		out.Data, err = s.WX.SubscribeCategories(ctx, token)
	case "public-templates":
		var q struct {
			Category int `json:"category_id"`
			Start    int `json:"start"`
			Limit    int `json:"limit"`
		}
		q.Limit = 20
		if !sub || !decode(in.Payload, &q) || q.Category <= 0 || q.Start < 0 || q.Limit < 1 || q.Limit > 30 {
			return out, errInput
		}
		out.Data, err = s.WX.PublicTemplates(ctx, token, q.Category, q.Start, q.Limit)
	case "keywords":
		var q struct {
			TID string `json:"tid"`
		}
		if !sub || !decode(in.Payload, &q) || !publicID.MatchString(q.TID) {
			return out, errInput
		}
		out.Data, err = s.WX.TemplateKeywords(ctx, token, q.TID)
	case "add":
		if sub {
			var q struct {
				TID   string `json:"tid"`
				Kids  []int  `json:"kid_list"`
				Scene string `json:"scene_desc"`
			}
			if !decode(in.Payload, &q) || !publicID.MatchString(q.TID) || len(q.Kids) < 2 || len(q.Kids) > 5 {
				return out, errInput
			}
			q.Scene = strings.TrimSpace(q.Scene)
			if q.Scene == "" || utf8.RuneCountInString(q.Scene) > 15 {
				return out, errInput
			}
			for i, k := range q.Kids {
				if k <= 0 || slices.Contains(q.Kids[:i], k) {
					return out, errInput
				}
			}
			out.TemplateID, err = s.WX.AddSubscribeTemplate(ctx, token, q.TID, q.Kids, q.Scene)
		} else {
			var q wxopen.AddTemplate
			if !decode(in.Payload, &q) || !id.MatchString(q.ShortID) {
				return out, errInput
			}
			seen := make(map[string]bool, len(q.Names))
			for _, k := range q.Names {
				if strings.TrimSpace(k) == "" || seen[k] {
					return out, errInput
				}
				seen[k] = true
			}
			out.TemplateID, err = s.WX.AddTraditionalTemplate(ctx, token, q)
		}
		if err == nil && !id.MatchString(out.TemplateID) {
			return Result{}, errUnknown
		}
		out.Data = map[string]string{"template_id": out.TemplateID}
	case "delete":
		var q struct {
			ID string `json:"template_id"`
		}
		if !decode(in.Payload, &q) || !id.MatchString(q.ID) {
			return out, errInput
		}
		out.TemplateID = q.ID
		if sub {
			err = s.WX.DeleteSubscribeTemplate(ctx, token, q.ID)
		} else {
			err = s.WX.DeleteTraditionalTemplate(ctx, token, q.ID)
		}
		out.Data = struct{}{}
	case "send":
		var msg wxopen.Notification
		if !decode(in.Payload, &msg) || !validMessage(msg, in.TargetOwnership) {
			return out, errInput
		}
		out.TemplateID = msg.TemplateID
		var mid string
		mid, err = s.WX.SendNotification(ctx, token, msg, sub)
		out.Data = Receipt{Accepted: err == nil, MsgID: mid}
	default:
		return out, errInput
	}
	return out, err
}
