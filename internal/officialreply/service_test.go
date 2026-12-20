package officialreply

import (
	"context"
	"errors"
	"strings"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/callback"
)

func sample() Rule {
	return Rule{Name: "营业时间", Enabled: true, Trigger: "exact", Keywords: []string{"时间", "OPEN"}, Reply: Reply{Type: "text", Content: "早上九点"}}
}

func TestMatch(t *testing.T) {
	r := sample()
	skip := r
	skip.Enabled = false
	partial := r
	partial.Trigger = "contains"
	prefix := r
	prefix.Trigger = "prefix"
	click := r
	click.Trigger = "click"
	follow := r
	follow.Trigger = "subscribe"
	follow.Keywords = nil
	photo := follow
	photo.Trigger = "image"
	cfg := Config{Enabled: true, Rules: []Rule{skip, r, prefix, partial, click, follow, photo}}
	for _, c := range []struct {
		kind, value string
		want        int
	}{
		{"text", " open ", 1},
		{"text", "时间表", 2},
		{"text", "营业时间", 3},
		{"click", "OPEN", 4},
		{"click", "open", -1},
		{"subscribe", "qrscene_12", 5},
		{"image", "", 6},
		{"unsubscribe", "", -1},
		{"text", "", -1},
		{"text", "你好", -1},
	} {
		if got := cfg.Match(c.kind, c.value); got != c.want {
			t.Errorf("%+v got %d", c, got)
		}
	}
	cfg.Enabled = false
	if cfg.Match("text", "时间") != -1 {
		t.Fatal("disabled")
	}
}

func TestValidation(t *testing.T) {
	for _, bad := range []func(*Rule){
		func(r *Rule) { r.Name = " " },
		func(r *Rule) { r.Keywords = []string{" "} },
		func(r *Rule) { r.Trigger = "event" },
		func(r *Rule) { r.Reply.Content = strings.Repeat("字", 683) },
		func(r *Rule) { r.Reply.Type = "audio" },
		func(r *Rule) { r.Reply = Reply{Type: "image"} },
		func(r *Rule) { r.Reply = Reply{Type: "news", Title: "标题", URL: "javascript:bad"} },
	} {
		r := sample()
		if err := (Config{Rules: []Rule{r}}).Validate(); err != nil {
			t.Fatal(err)
		}
		bad(&r)
		if err := (Config{Rules: []Rule{r}}).Validate(); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
}

func TestMedia(t *testing.T) {
	for kind, want := range map[string]string{
		"image": "<Image><MediaId>id</MediaId></Image>",
		"voice": "<Voice><MediaId>id</MediaId></Voice>",
		"video": "<Video><MediaId>id</MediaId></Video>",
		"news":  "<ArticleCount>1</ArticleCount><Articles><item><Title>标题</Title><Url>https://example.com</Url></item></Articles>",
	} {
		r := Reply{Type: kind, MediaID: "id", Title: "标题", URL: "https://example.com"}
		b, err := r.marshal(&callback.Message{})
		if err != nil || !strings.Contains(string(b), want) {
			t.Errorf("%s %v", b, err)
		}
	}
}

func TestRoute(t *testing.T) {
	failure := errors.New("read")
	h := Handler{Load: func(context.Context, int64, string, string) (Config, error) { return Config{}, failure }}
	m := &callback.Message{AuthorizerAppid: "wx", MsgType: "text", FromUserName: "user", ToUserName: "gh"}
	if _, err := h.HandleWithReply(t.Context(), m, 1, "new"); !errors.Is(err, failure) {
		t.Fatal("read error must be retriable")
	}
	for _, tc := range []struct {
		tid                  int64
		binding, kind, event string
	}{
		{1, "", "text", ""},
		{1, "new", "event", "weapp_audit_success"},
		{0, "new", "text", ""},
	} {
		m.MsgType, m.Event = tc.kind, tc.event
		if b, err := h.HandleWithReply(t.Context(), m, tc.tid, tc.binding); err != nil || b != nil {
			t.Fatalf("should skip lookup: %q %v", b, err)
		}
	}
	h.Load = func(_ context.Context, tid int64, app, binding string) (Config, error) {
		if tid != 1 || app != "wx" || binding != "new" {
			t.Fatalf("wrong lookup: %d %s %s", tid, app, binding)
		}
		return Config{Enabled: true, Rules: []Rule{sample()}}, nil
	}
	if b, err := h.HandleWithReply(t.Context(), m, 1, "new"); err != nil || b != nil {
		t.Fatalf("unexpected reply: %q %v", b, err)
	}
	m.Content = "open"
	b, err := h.HandleWithReply(t.Context(), m, 1, "new")
	if err != nil || !strings.Contains(string(b), "<ToUserName>user</ToUserName><FromUserName>gh</FromUserName>") || !strings.Contains(string(b), "<Content>早上九点</Content>") {
		t.Fatalf("%q %v", b, err)
	}
}
