package notification

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

type fakeTokens struct{}

func (fakeTokens) Token(context.Context, string) (string, error) { return "token", nil }
func (fakeTokens) Invalidate(context.Context, string) error      { return nil }
func TestNotificationChannels(t *testing.T) {
	wechatCalls := 0
	var path string
	wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wechatCalls++
		path = r.URL.Path
		_, _ = w.Write([]byte(`{"errcode":0,"msgid":9876543210123456789}`))
	}))
	defer wx.Close()
	s := Service{WX: wxopen.NewClient(wxopen.WithBaseURL(wx.URL)), Tokens: fakeTokens{}}
	in := Request{Kind: "oa_template", Action: "send", Payload: []byte(`{"touser":"openid","template_id":"abc","data":{"thing1":{"value":"hello"}},"miniprogram":{"appid":"wx_mp","pagepath":"pages/a"}}`), TargetOwnership: "now"}
	a := provider.Access{AppID: "wx_a", Verified: true, ServiceAccount: true, FuncIDs: []int{89}}
	call := func(check func() error) error {
		res, err := s.Execute(provider.WithAccess(t.Context(), a), in, check)
		if err == nil && res.Data.(Receipt).MsgID != "9876543210123456789" {
			t.Fatal(res)
		}
		return err
	}
	ok := func() error { return nil }
	if !errors.Is(call(ok), provider.ErrForbidden) {
		t.Fatal("89 allowed template")
	}
	a.FuncIDs = nil
	if !errors.Is(call(ok), provider.ErrForbidden) {
		t.Fatal("empty grants allowed template")
	}
	in.Kind = "oa_subscribe"
	for _, grants := range [][]int{nil, {7}, {100}, {101}} {
		a.FuncIDs = grants
		if !errors.Is(call(ok), provider.ErrForbidden) {
			t.Fatal("unexpected subscription access", grants)
		}
	}
	a.FuncIDs = []int{89}
	a.ServiceAccount = false
	if !errors.Is(call(ok), provider.ErrForbidden) {
		t.Fatal("ordinary account")
	}
	a.ServiceAccount = true
	a.Verified = false
	if !errors.Is(call(ok), provider.ErrForbidden) {
		t.Fatal("unverified")
	}
	a.Verified = true
	allowed := call(func() error { return provider.ErrForbidden }) == nil
	if allowed || wechatCalls != 0 {
		t.Fatal("目标归属变更后仍可发送")
	}
	if err := call(ok); err != nil {
		t.Fatal(err)
	}
	subscribePath := path
	a.FuncIDs = []int{7}
	in.Kind = "oa_template"
	if err := call(ok); err != nil {
		t.Fatal(err)
	}
	templatePath := path
	for _, grant := range []int{100, 101} {
		a.FuncIDs = []int{grant}
		if err := call(ok); err != nil || path != templatePath {
			t.Fatal(grant, err, path)
		}
	}
	if wechatCalls != 4 {
		t.Fatal(wechatCalls)
	}
	if subscribePath != "/cgi-bin/message/subscribe/bizsend" || templatePath != "/cgi-bin/message/template/send" {
		t.Fatal("服务号路由错误")
	}
}

type retryTokens struct {
	fakeTokens
	invalidations int
}

func (t *retryTokens) Invalidate(context.Context, string) error { t.invalidations++; return nil }

func TestNotificationUnknownAndToken(t *testing.T) {
	for _, tc := range []struct {
		reply                string
		want, calls, retries int
	}{
		{`{"errcode":40001}`, 40005, 2, 1},
		{`{"errcode":45009}`, 40005, 1, 0},
		{"disconnect", 50203, 1, 0},
		{`{}`, 50203, 1, 0},
		{`{"errcode":`, 50203, 1, 0},
	} {
		calls, checks := 0, 0
		wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if tc.reply == "disconnect" {
				if n, err := io.Copy(io.Discard, r.Body); err != nil || n == 0 {
					t.Error("empty request")
				}
				panic(http.ErrAbortHandler)
			}
			_, _ = w.Write([]byte(tc.reply))
		}))
		tokens := &retryTokens{}
		s := Service{WX: wxopen.NewClient(wxopen.WithBaseURL(wx.URL)), Tokens: tokens}
		in := Request{Kind: "oa_template", Action: "send", Payload: []byte(`{"touser":"openid","template_id":"abc","data":{"thing1":{"value":"hello"}}}`)}
		ctx := provider.WithAccess(t.Context(), provider.Access{AppID: "wx_a", ServiceAccount: true, Verified: true, FuncIDs: []int{7}})
		_, err := s.Execute(ctx, in, func() error { checks++; return nil })
		wx.Close()
		code, _, _ := Failure(err)
		if code != tc.want || checks != tc.calls || calls != tc.calls || tokens.invalidations != tc.retries {
			t.Errorf("%s: %d %d %d %d", tc.reply, code, checks, calls, tokens.invalidations)
		}
	}
}
