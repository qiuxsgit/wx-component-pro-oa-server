package wxopen

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMassDuplicateTicket(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			To     []string          `json:"touser"`
			MP     map[string]string `json:"mpnews"`
			Client string            `json:"clientmsgid"`
		}
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil || len(v.To) != 2 || v.MP["media_id"] != "mid" || v.Client != "x" || r.URL.Path != "/cgi-bin/message/mass/send" {
			t.Errorf("bad payload %+v", v)
		}
		_, _ = w.Write([]byte(`{"errcode":45065,"msg_id":9007199254740997}`))
	}))
	defer s.Close()
	ticket, err := NewClient(WithBaseURL(s.URL)).SendMass(t.Context(), "tk", MassInput{MediaID: "mid", OpenIDs: []string{"a", "b"}, ClientID: "x"})
	if err != nil || ticket.MsgID != "9007199254740997" {
		t.Fatal(ticket, err)
	}
}

func TestDeleteNewsNeedsReceipt(t *testing.T) {
	for _, body := range []string{"", "{}", "<html/>"} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
		client := NewClient(WithBaseURL(s.URL))
		if err := client.DeleteNews(t.Context(), "key", "article", "", 1); err == nil {
			t.Errorf("accepted %q", body)
		}
		s.Close()
	}
}
