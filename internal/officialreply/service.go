package officialreply

import (
	"context"
	"encoding/xml"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/callback"
)

// Match 返回第一条命中的下标，-1 交给事件转发。测试匹配与真实消息共用。
func (c Config) Match(kind, value string) int {
	if !c.Enabled {
		return -1
	}
	if kind == "text" {
		value = strings.ToLower(strings.TrimSpace(value))
	}
	for i, r := range c.Rules {
		if !r.Enabled {
			continue
		}
		if kind == r.Trigger && len(r.Keywords) == 0 {
			return i
		}
		for _, k := range r.Keywords {
			if kind != "text" {
				if kind == r.Trigger && value == k {
					return i
				}
				continue
			}
			k = strings.ToLower(k)
			if (r.Trigger == "exact" && value == k) ||
				(r.Trigger == "contains" && strings.Contains(value, k)) ||
				(r.Trigger == "prefix" && strings.HasPrefix(value, k)) {
				return i
			}
		}
	}
	return -1
}

type Handler struct {
	Save func(context.Context, int64, string, string, Config) (Config, error)
	Load func(context.Context, int64, string, string) (Config, error)
}

func (h Handler) HandleWithReply(ctx context.Context, m *callback.Message, tid int64, binding string) ([]byte, error) {
	kind, value := m.MsgType, m.Content
	switch kind {
	case "event":
		kind, value = strings.ToLower(m.Event), m.EventKey
		if kind != "subscribe" && kind != "click" && kind != "scan" {
			kind = ""
		}
	case "text", "image", "voice", "video", "location", "link":
	default:
		kind = ""
	}
	// 没有命中规则时返回空结果，由服务商继续下推。
	if kind != "" && tid > 0 && binding != "" && m.FromUserName != "" && m.ToUserName != "" {
		cfg, err := h.Load(ctx, tid, m.AuthorizerAppid, binding)
		if err != nil {
			return nil, err
		}
		if i := cfg.Match(kind, value); i >= 0 {
			return cfg.Rules[i].Reply.marshal(m)
		}
	}
	return nil, nil
}

type media struct {
	MediaID string `xml:"MediaId"`
}

type article struct {
	Title       string
	Description string `xml:",omitempty"`
	PicURL      string `xml:"PicUrl,omitempty"`
	URL         string `xml:"Url"`
}

type articles struct {
	Item article `xml:"item"`
}

type message struct {
	XMLName                  xml.Name `xml:"xml"`
	ToUserName, FromUserName string
	CreateTime               int64
	MsgType                  string
	Content                  string `xml:",omitempty"`
	Image, Voice, Video      *media
	ArticleCount             int `xml:",omitempty"`
	Articles                 *articles
}

func (b Reply) marshal(m *callback.Message) ([]byte, error) {
	out := message{ToUserName: m.FromUserName, FromUserName: m.ToUserName, CreateTime: time.Now().Unix(), MsgType: b.Type}
	switch b.Type {
	case "text":
		out.Content = b.Content
	case "image":
		out.Image = &media{b.MediaID}
	case "voice":
		out.Voice = &media{b.MediaID}
	case "video":
		out.Video = &media{b.MediaID}
	case "news":
		out.ArticleCount = 1
		out.Articles = &articles{article{b.Title, b.Description, b.PicURL, b.URL}}
	}
	return xml.Marshal(out)
}
