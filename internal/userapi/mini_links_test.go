package userapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
	"github.com/gin-gonic/gin"
)

const miniID = "wx1234567890123456"

func miniRequest(t *testing.T, action, items string, writeCode int, access *provider.Access, header bool) (string, int32) {
	t.Helper()
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/internal/oa/session":
			_, _ = w.Write([]byte(`{"code":200,"data":{"operator_id":"1","binding":"b","permissions":["oa.miniprogram.manage"],"func_ids":[33]}}`))
		case "/api/v1/internal/oa/authorizer-token":
			_, _ = w.Write([]byte(`{"code":200,"data":{"access_token":"test"}}`))
		case "/cgi-bin/wxopen/wxamplinkget":
			_, _ = fmt.Fprintf(w, `{"errcode":0,"wxopens":{"items":[%s]}}`, items)
		case "/cgi-bin/wxopen/wxamplink", "/cgi-bin/wxopen/wxampunlink":
			writes.Add(1)
			if writeCode < 0 {
				panic(http.ErrAbortHandler)
			}
			_, _ = fmt.Fprintf(w, `{"errcode":%d,"errmsg":"secret"}`, writeCode)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	p, err := provider.New(srv.URL, "ak_test", "test")
	if err != nil {
		t.Fatal(err)
	}
	a := provider.Access{Client: p, Session: "s", TenantID: 1, UserID: 1, AppID: "oa", Binding: "b", Permissions: []string{"oa.miniprogram.manage"}, FuncIDs: []int{33}}
	if access != nil {
		a = *access
		a.Client = p
	}
	h := New(Deps{OfficialContent: officialcontent.New(officialcontent.Deps{Wx: wxopen.NewClient(wxopen.WithBaseURL(srv.URL)), Tokens: provider.Tokens{Client: p}, Cache: cache.NewLocal()})})
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/tenants/1/authorizers/oa/mini-links/"+action, strings.NewReader(`{"appid":"`+miniID+`"}`))
	if header {
		req.Header.Set("X-Workspace-Request", "1")
	}
	h.ServeHTTP(w, req.WithContext(provider.WithAccess(req.Context(), a)))
	return w.Body.String(), writes.Load()
}
func TestMiniLinksAccess(t *testing.T) {
	for _, a := range []provider.Access{
		{TenantID: 2, AppID: "oa", UserID: 1, Binding: "b", FuncIDs: []int{33}, Permissions: []string{"oa.miniprogram.manage"}},
		{TenantID: 1, AppID: "oa", UserID: 1, Binding: "b", FuncIDs: []int{33}, Permissions: []string{"oa.menu.manage"}},
		{TenantID: 1, AppID: "oa", UserID: 1, Binding: "b", Permissions: []string{"oa.miniprogram.manage"}},
	} {
		if b, n := miniRequest(t, "link", "", 0, &a, true); n != 0 || !strings.Contains(b, `"code":40`) {
			t.Fatal(b, n)
		}
	}
	if b, n := miniRequest(t, "link", "", 0, nil, false); n != 0 || !strings.Contains(b, `"code":400`) {
		t.Fatal(b, n)
	}
}
func TestMiniLinksState(t *testing.T) {
	for _, s := range []int{1, 2, 3, 12, 88} {
		item := fmt.Sprintf(`{"appid":"%s","status":%d}`, miniID, s)
		for _, op := range []string{"link", "unlink"} {
			want := op == "link" && s == 3 || op == "unlink" && s == 1
			b, n := miniRequest(t, op, item, 0, nil, true)
			if (n == 1) != want || strings.Contains(b, `"code":200`) != want {
				t.Fatal(s, op, b, n)
			}
		}
	}
	if b, n := miniRequest(t, "link", `{"status":3}`, 0, nil, true); n != 1 || !strings.Contains(b, `"code":200`) {
		t.Fatal(b, n)
	}
}
func TestMiniLinksTimeout(t *testing.T) {
	if b, n := miniRequest(t, "link", "", -1, nil, true); n != 1 || !strings.Contains(b, "核对") {
		t.Fatal(b, n)
	}
}
func TestMiniLinkErrors(t *testing.T) {
	for code, want := range map[int]string{89010: "邀请", 89035: "小程序管理员", 89015: "已关联", 89245: "允许公众号关联此小程序", 89016: "同主体", 89011: "附近", 99999: "请求编号"} {
		b, n := miniRequest(t, "link", "", code, nil, true)
		if n != 1 || !strings.Contains(b, want) || !strings.Contains(b, fmt.Sprint(code)) || strings.Contains(b, "secret") {
			t.Error(b, n)
		}
	}
	for code, want := range map[int]string{45064: "菜单中有小程序尚未关联当前公众号", 40016: "数量", 40018: "名称", 40020: "链接", 45009: "频率"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/menu/publish", nil)
		menuError(c, &wxopen.APIError{ErrCode: code, ErrMsg: "secret"})
		b := w.Body.String()
		if !strings.Contains(b, want) || strings.Contains(b, "secret") || code == 45064 && !strings.Contains(b, `"subCode":50204`) {
			t.Error(b)
		}
	}
}
