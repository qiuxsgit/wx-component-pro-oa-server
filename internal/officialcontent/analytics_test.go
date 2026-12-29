package officialcontent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func TestAnalyticsSyncAndReport(t *testing.T) {
	db := testdb.Open(t)
	scope := Scope{TenantID: 631450, AppID: "wx-analytics-test"}
	ids := testdb.IDGen(t, db, "official_analytics_day", "official_publish_job")
	t.Cleanup(func() {
		testdb.Exec(t, db, "DELETE FROM official_analytics_day WHERE tenant_id=?", scope.TenantID)
		testdb.Exec(t, db, "DELETE FROM official_publish_job WHERE tenant_id=?", scope.TenantID)
	})
	now := time.Now().UTC()
	day := now.In(time.FixedZone("UTC+8", 8*3600)).AddDate(0, 0, -1)
	last := day.Format(time.DateOnly)
	first := day.AddDate(0, 0, -1).Format(time.DateOnly)
	sent := day.UTC()
	var failOnce atomic.Bool
	failOnce.Store(true)
	wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q map[string]string
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		a, b := q["begin_date"], q["end_date"]
		if r.URL.Query().Get("access_token") != "test-token" || b > last || r.Method != "POST" {
			t.Error("bad datacube request")
		}
		if r.URL.Path == "/datacube/getbizsummary" {
			end, _ := time.Parse(time.DateOnly, b)
			if end.AddDate(0, 0, -29).Format(time.DateOnly) != a {
				t.Error("invalid summary range", q)
			}
			_, _ = fmt.Fprintf(w, `{"is_delay":"false","list":[{"ref_date":"%s","detail":{"read_user":4}}]}`, b)
			return
		}
		if a != b {
			t.Error("expected a single day")
		}
		if a == first && r.URL.Path == "/datacube/getarticleread" && failOnce.Swap(false) {
			_, _ = w.Write([]byte(`{"errcode":-1}`))
			return
		}
		if a == first && r.URL.Path == "/datacube/getarticletotaldetail" {
			_, _ = fmt.Fprintf(w, `{"list":[{"msgid":"9007199254740993_1","ref_date":"%[1]s","title":"首篇","publish_type":0,"detail_list":[{"stat_date":"%[2]s","read_user":4},{"stat_date":"%[1]s","read_user":2}]},{"msgid":"9007199254740993_1","ref_date":"%[1]s","detail_list":[{"stat_date":"%[1]s","read_user":2}]}],"is_delay":false}`, a, last)
			return
		}
		if a == last && r.URL.Path == "/datacube/getarticleshare" {
			_, _ = fmt.Fprintf(w, `{"list":[{"msgid":"9007199254740993_1","ref_date":"%s","detail":{"share_user":3}}],"is_delay":true}`, a)
			return
		}
		_, _ = w.Write([]byte(`{"list":[],"is_delay":false}`))
	}))
	defer wx.Close()
	s := New(Deps{Jobs: NewRepository(db, ids), Tokens: publishTestAccount{}, Profiles: publishTestAccount{}, Wx: wxopen.NewClient(wxopen.WithBaseURL(wx.URL))})
	access := provider.Access{TenantID: scope.TenantID, AppID: scope.AppID, Binding: "current", FuncIDs: []int{7}, Verified: true}
	ctx := provider.WithAccess(t.Context(), access)
	if err := s.SyncAnalytics(ctx, scope); err == nil {
		t.Fatal("should report failed day")
	}
	partial, err := s.Analytics(ctx, scope)
	if err != nil || partial.Error == "" || partial.Running || len(partial.Articles) != 1 {
		t.Fatal(partial, err)
	}
	if err := s.SyncAnalytics(ctx, scope); err != nil {
		t.Fatal(err)
	}
	job := PublishJob{tenantID: scope.TenantID, appID: scope.AppID, private: taskData{Binding: access.Binding}, MediaID: "private-media", SubmittedAt: now, Status: "succeeded", MessageDataID: "9007199254740993", Delivery: Delivery{Mode: "mass", ExecutedAt: &sent}, Articles: []wxopen.OfficialArticle{articleFixture(t, `{"title":"首篇","content":"private-body"}`)}}
	if err := json.Unmarshal([]byte(`[{"index":1,"total_count":12,"filter_count":10,"sent_count":9,"error_count":1,"msg_id":"123"},{"index":2,"msg_id":"124"}]`), &job.Batches); err != nil {
		t.Fatal(err)
	}
	if err := s.Jobs.create(ctx, &job); err != nil {
		t.Fatal(err)
	}
	report, err := s.Analytics(ctx, scope)
	if err != nil || len(report.Articles) != 1 || len(report.Mass) != 1 || !report.Delayed || report.Error != "" {
		t.Fatalf("unexpected report %+v %v", report, err)
	}
	item := report.Articles[0]
	if *item.Total.Read != 4 || *item.Trend[last].Share != 3 || item.Trend[last].Read != nil {
		t.Fatalf("unexpected article %+v", item)
	}
	raw, _ := json.Marshal(report)
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), `"msg_id"`) {
		t.Fatalf("private fields in %s", raw)
	}
	if *report.Mass[0].Batches[0].ErrorCount != 1 || report.Mass[0].Batches[1].SentCount != nil {
		t.Fatal("invented counts")
	}
	testdb.Exec(t, db, "UPDATE official_analytics_day SET running_until=UTC_TIMESTAMP()+INTERVAL 1 MINUTE WHERE tenant_id=? AND ref_date=?", scope.TenantID, last)
	if err := s.SyncAnalytics(ctx, scope); err == nil {
		t.Fatal("concurrent execution should not count as successful daily refresh")
	}
	access.Binding = "previous"
	other, err := s.Analytics(provider.WithAccess(ctx, access), scope)
	if err != nil || len(other.Articles)+len(other.Mass)+len(other.Days) != 0 {
		t.Fatal("ownership mismatch", err)
	}
}

func TestAnalyticsDelayedRefreshKeepsConfirmedTrend(t *testing.T) {
	const date = "2026-10-01"
	const article = "123_1"
	read := 41
	day := statsDay{Trend: map[string]trendPoint{article: {Read: &read}}}
	err := day.pullArticles(date, date, func(method, begin, end string) (wxopen.AnalyticsResult, error) {
		return wxopen.AnalyticsResult{Delay: json.RawMessage(`"true"`), List: []wxopen.AnalyticsRow{}}, nil
	})
	if err != nil || !day.Delayed || day.Trend[article].Read == nil || *day.Trend[article].Read != read {
		t.Fatalf("lost confirmed data: %+v %v", day, err)
	}
}

func TestAnalyticsDelayedRefreshAcceptsConfirmedZero(t *testing.T) {
	const date = "2026-06-01"
	old, zero := 30, 0
	day := statsDay{
		Summary:  &wxopen.Metrics{Read: &old},
		Articles: map[string]ArticleStats{"9": {MsgID: "9", Date: date, Title: "标题", Total: wxopen.Metrics{Date: date, Read: &old}}},
	}
	row := wxopen.AnalyticsRow{Date: date, MsgID: "9"}
	day.mergeSummary(&wxopen.Metrics{}, false)
	day.mergeArticleTotals(date, date, []wxopen.AnalyticsRow{row}, false)
	if !day.SummaryDelay || day.ArticleDelay == nil || !*day.ArticleDelay || day.Articles["9"].Total.Read == nil || *day.Articles["9"].Total.Read != old || day.Summary.Read == nil || *day.Summary.Read != old {
		t.Fatal(day)
	}
	row.Totals = []wxopen.Metrics{{Date: date, Read: &zero}}
	day.mergeSummary(&wxopen.Metrics{Read: &zero}, false)
	day.mergeArticleTotals(date, date, []wxopen.AnalyticsRow{row}, false)
	item := day.Articles["9"]
	if day.SummaryDelay || day.ArticleDelay == nil || *day.ArticleDelay || item.Title != "标题" || item.Total.Read == nil || *item.Total.Read != 0 || day.Summary.Read == nil || *day.Summary.Read != 0 {
		t.Fatal(day)
	}
}
