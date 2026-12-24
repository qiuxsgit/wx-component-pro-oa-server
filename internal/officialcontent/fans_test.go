package officialcontent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func TestSortedFanScenes(t *testing.T) {
	for _, tc := range []struct {
		input []string
		want  string
	}{
		{nil, "[]"},
		{[]string{"B", "A", "B"}, `["A","B"]`},
	} {
		scenes := fanSet{}
		for _, scene := range tc.input {
			scenes[scene] = true
		}
		got, err := json.Marshal(sortedFanScenes(scenes))
		if err != nil || string(got) != tc.want {
			t.Fatalf("scenes = %s, want %s, err = %v", got, tc.want, err)
		}
	}
}

func TestFanTagMergeRemovalAndPartialSuccess(t *testing.T) {
	local, remote := fanSet{}, fanSet{}
	for i := 1; i <= 100; i++ {
		local[fmt.Sprint(i)] = true
	}
	for i := 41; i <= 120; i++ {
		remote[fmt.Sprint(i)] = true
	}
	tag := fanTag{ID: "1", WXID: "5", Local: true, Members: local, Actual: fanSet{}}
	tag.pull(remote, true)
	if len(tag.Members) != 120 || tag.summary().Pending != 40 {
		t.Fatal(tag.summary())
	}
	actual := fanSet{}
	for i := 4; i <= 120; i++ {
		actual[fmt.Sprint(i)] = true
	}
	tag.pull(actual, false)
	if tag.summary().Pending != 3 || len(tag.Members) != 120 {
		t.Fatal(tag.summary())
	}
	if _, _, err := resolveFans(Audience{Kind: "tag", TagID: "5"}, []fanTag{tag}, nil); err == nil {
		t.Fatal("partial tag cannot send")
	}
	tag.pull(tag.Members, false)
	delete(actual, "6")
	tag.pull(actual, false)
	if tag.Members["6"] {
		t.Fatal("removed member restored")
	}
}

func TestFanAudience(t *testing.T) {
	rows := []Fan{{ID: "1", OpenID: "a"}, {ID: "2", OpenID: "b"}, {ID: "3", OpenID: "c"}}
	tags := []fanTag{{ID: "10", Members: fanSet{"1": true, "2": true}}, {ID: "11", Members: fanSet{"2": true, "3": true}}, {ID: "12", Members: fanSet{"1": true}}}
	for _, tc := range []struct {
		a    Audience
		want []string
	}{
		{Audience{Kind: "openids", OpenIDs: []string{"off", "b", "a", "b"}}, []string{"b", "a"}},
		{Audience{Kind: "filter", Include: []string{"10", "11"}, MatchAll: true}, []string{"b"}},
		{Audience{Kind: "filter", Include: []string{"10", "11"}, Exclude: []string{"12"}}, []string{"b", "c"}},
	} {
		_, got, err := resolveFans(tc.a, tags, rows)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatalf("%+v %v", got, err)
		}
	}
	for _, a := range []Audience{{Kind: "filter"}, {Kind: "filter", Include: []string{"404"}}, {Kind: "tag"}, {Kind: "all", Include: []string{"10"}}} {
		if _, _, err := resolveFans(a, tags, rows); err == nil {
			t.Fatalf("unsafe audience %+v", a)
		}
	}
}

func TestFanIncompleteSyncStops(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"total":2,"count":1,"data":{"openid":["a"]}}`))
	}))
	defer upstream.Close()
	svc := New(Deps{Wx: wxopen.NewClient(wxopen.WithBaseURL(upstream.URL))})
	if _, err := svc.pullFans(t.Context(), "token", nil); err == nil {
		t.Fatal("accepted incomplete list")
	}
}
