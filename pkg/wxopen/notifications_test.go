package wxopen

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNotificationWire(t *testing.T) {
	wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		b := string(raw)
		if r.URL.Query().Get("access_token") != "token" {
			t.Error("no token")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /cgi-bin/message/subscribe/bizsend":
			if !strings.Contains(b, `"page":"https://example.com"`) || strings.Contains(b, "url") || strings.Contains(b, "lang") {
				t.Error(b)
			}
		case "POST /cgi-bin/message/template/send":
			if !strings.Contains(b, `"url":"https://example.com"`) || strings.Contains(b, "page") {
				t.Error(b)
			}
		case "POST /cgi-bin/template/api_add_template":
			if b != `{"template_id_short":"47123","keyword_name_list":["地点","日期"]}` {
				t.Error(b)
			}
			_, _ = io.WriteString(w, `{"errcode":0,"template_id":"tpl"}`)
			return
		case "GET /cgi-bin/template/get_all_private_template":
			_, _ = io.WriteString(w, `{"template_list":[{"template_id":"tpl","primary_industry":"行业","content":"{{date1.DATA}}"}]}`)
			return
		case "POST /cgi-bin/template/del_private_template":
			if b != `{"template_id":"tpl"}` {
				t.Error(b)
			}
		default:
			t.Error(r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"errcode":0}`)
	}))
	defer wx.Close()
	c := NewClient(WithBaseURL(wx.URL))
	for _, sub := range []bool{true, false} {
		if _, err := c.SendNotification(t.Context(), "token", Notification{URL: "https://example.com"}, sub); err != nil {
			t.Fatal(err)
		}
	}
	id, err := c.AddTraditionalTemplate(t.Context(), "token", AddTemplate{"47123", []string{"地点", "日期"}})
	if err != nil || id != "tpl" {
		t.Fatal(id, err)
	}
	list, err := c.TraditionalTemplates(t.Context(), "token")
	if err != nil || list.Total != 1 || list.Items[0].Primary != "行业" {
		t.Fatal(list, err)
	}
	if err := c.DeleteTraditionalTemplate(t.Context(), "token", id); err != nil {
		t.Fatal(err)
	}
}

func TestSubscribeTemplateEnums(t *testing.T) {
	wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"errcode":0,"data":[{"priTmplId":"id","keywordEnumValueList":[{"keywordCode":"phrase1","enumValueList":["成功"]},{"keywordCode":"phrase2","enumValueList":null},{"keywordCode":"phrase3","enumValueList":[]}]}]}`)
	}))
	defer wx.Close()
	list, err := NewClient(WithBaseURL(wx.URL)).SubscribeTemplates(t.Context(), "token")
	if err != nil || len(list.Items) != 1 || len(list.Items[0].Enums) != 1 || len(list.Items[0].Enums["phrase1"]) != 1 {
		t.Fatal(list, err)
	}
}
