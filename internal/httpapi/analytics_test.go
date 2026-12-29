package httpapi

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-common/accesskey"
	"gitee.com/qiuxsgit/wx-component-pro-common/idgen"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/cache"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialreply"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

type analyticsDB struct {
	driver.Connector
	begin, end   string
	errorChanged bool
	driver.Conn
	days map[string][]byte
}

func (d *analyticsDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *analyticsDB) Close() error                                 { return nil }
func (d *analyticsDB) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "FROM official_publish_job") {
		return &analyticsRows{}, nil
	}
	if !strings.Contains(query, "tenant_id=? AND appid=? AND ownership_binding=?") || args[0].Value != int64(7) || args[1].Value != "wxOA" || args[2].Value != "101" {
		return nil, fmt.Errorf("wrong query scope %v", args)
	}
	d.begin, d.end = args[3].Value.(string), args[4].Value.(string)
	var rows analyticsRows
	for date, payload := range d.days {
		day, err := time.Parse(time.DateOnly, date)
		if err != nil {
			return nil, err
		}
		rows = append(rows, []driver.Value{day, payload, false, ""})
	}
	return &rows, nil
}
func (d *analyticsDB) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(query, "last_error=") && args[0].Value != nil {
		d.errorChanged = true
	}
	if strings.Contains(query, "UPDATE payload=") {
		if args[1].Value != int64(7) || args[2].Value != "wxOA" || args[3].Value != "101" {
			return nil, fmt.Errorf("wrong write scope %v", args)
		}
		d.days[args[4].Value.(string)] = args[5].Value.([]byte)
	}
	return driver.RowsAffected(1), nil
}

type analyticsRows [][]driver.Value

func (*analyticsRows) Columns() []string {
	return []string{"ref_date", "payload", "running", "last_error"}
}
func (*analyticsRows) Close() error { return nil }
func (r *analyticsRows) Next(v []driver.Value) error {
	if len(*r) == 0 {
		return io.EOF
	}
	copy(v, (*r)[0])
	*r = (*r)[1:]
	return nil
}

func analyticsRouter(t *testing.T, db *analyticsDB, serve http.HandlerFunc) http.Handler {
	t.Helper()
	return analyticsRouterWithTokens(t, db, mcpReadTokens{}, serve)
}

func analyticsRouterWithTokens(t *testing.T, db *analyticsDB, tokens officialcontent.TokenProvider, serve http.HandlerFunc) http.Handler {
	t.Helper()
	upstream := httptest.NewServer(serve)
	t.Cleanup(upstream.Close)
	client, err := provider.New(upstream.URL, "ak_test", "test-only")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB := sql.OpenDB(db)
	t.Cleanup(func() { _ = sqlDB.Close() })
	local := cache.NewLocal()
	content := officialcontent.New(officialcontent.Deps{
		Jobs: officialcontent.NewRepository(sqlDB, idgen.New(local, 1, 1)), Tokens: tokens,
		Profiles: client, Wx: wxopen.NewClient(wxopen.WithBaseURL(upstream.URL)),
	})
	router := New(nil)
	RegisterInternal(router, "ak_test", "test-only", local, content, officialreply.Handler{}, client)
	return router
}

func analyticsRequest(t *testing.T, body string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/internal/oa/analytics", strings.NewReader(body))
	if err := accesskey.NewSigner("ak_test", "test-only").Sign(req, []byte(body)); err != nil {
		t.Fatal(err)
	}
	return req
}

const statsRequest = `{"tenant_id":"7","appid":"wxOA","ownership_binding":"101","begin":"2026-06-01","end":"2026-06-01"}`

func TestAnalyticsSignedScope(t *testing.T) {
	var calls atomic.Int32
	r := analyticsRouter(t, &analyticsDB{}, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		sig, parseErr := accesskey.Parse(r.Header, time.Now())
		if err != nil || parseErr != nil || !sig.Verify(r, body, "test-only") || r.RequestURI != "/api/v1/internal/oa/account" || string(body) != `{"tenant_id":"7","appid":"wxOA","capability":"operations","binding":"101"}` {
			t.Error("invalid provider check")
		}
		_, _ = io.WriteString(w, `{"code":403}`)
	})
	req := analyticsRequest(t, statsRequest)
	replay := analyticsRequest(t, statsRequest)
	replay.Header = req.Header.Clone()
	bad := analyticsRequest(t, statsRequest)
	bad.Header = nil
	for _, tc := range []struct {
		req  *http.Request
		code int
	}{{bad, 401}, {req, 403}, {replay, 401}, {analyticsRequest(t, strings.Replace(statsRequest, `"7"`, `7`, 1)), 400}, {analyticsRequest(t, strings.Replace(statsRequest, `2026-06-01`, `2026-01-01`, 1)), 400}} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, tc.req)
		if w.Code != tc.code || w.Body.Len() != 0 {
			t.Errorf("want %d, got %d %s", tc.code, w.Code, w.Body)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("provider called %d times", calls.Load())
	}
}

type statsRow struct {
	Date, Kind, State string
	Code              int `json:"wx_code"`
	Values            map[string]float64
	Groups            map[string][]struct {
		ID, Name string
		Values   map[string]float64
		Labels   map[string]string
	}
}

func requestStats(t *testing.T, r http.Handler, body string) map[string]statsRow {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, analyticsRequest(t, body))
	var result struct{ Days []statsRow }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Days) == 0 || strings.Contains(w.Body.String(), "private") {
		t.Fatal(w.Code, w.Body)
	}
	days := map[string]statsRow{}
	for _, row := range result.Days {
		key := row.Date + "/" + row.Kind
		if _, ok := days[key]; ok {
			t.Fatal("duplicate key", key)
		}
		days[key] = row
	}
	return days
}

func TestAnalyticsCachedPermissionsAndSources(t *testing.T) {
	const raw = `{"Summary":{"read_user":410,"read_user_source":[{"scene_desc":"全部","user_count":410},{"scene_desc":"全部","user_count":410},{"scene_desc":"搜一搜","user_count":0},{"scene_desc":"朋友圈","user_count":20}],"read_subscribe_user":51},"Articles":{"9_1":{"msgid":"9_1","date":"2026-06-01","title":"private","total":{"read_user":23}}},"Delayed":true}`
	for _, tc := range []struct {
		verified          bool
		ids, oa, articles string
	}{{false, "[2,7]", "blocked", "blocked"}, {true, "[2]", "blocked", "blocked"}, {true, "[7]", "ok", "delayed"}} {
		db := &analyticsDB{days: map[string][]byte{"2026-06-01": []byte(raw)}}
		r := analyticsRouter(t, db, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/internal/oa/account" {
				t.Error("local read requested WeChat")
			}
			_, _ = fmt.Fprintf(w, `{"code":200,"data":{"component_appid":"private","binding":"101","verified":%t,"func_ids":%s}}`, tc.verified, tc.ids)
		})
		days := requestStats(t, r, statsRequest)
		oa := days["2026-06-01/oa"]
		articles := days["2026-06-01/articles"]
		if len(days) != 3 || oa.State != tc.oa || articles.State != tc.articles || len(articles.Groups) > 0 {
			t.Fatal(days)
		}
		if tc.oa == "blocked" {
			if len(oa.Values)+len(oa.Groups) != 0 {
				t.Fatal("permission leak", oa)
			}
			continue
		}
		if oa.Values["oa_read_daily_avg"] != 410 || len(oa.Values) != 1 || len(oa.Groups["sources"]) != 2 || days["2026-06-01/fans"].State != "blocked" {
			t.Fatal(days)
		}
	}
}

func TestAnalyticsPermissionCodeOnly(t *testing.T) {
	db := &analyticsDB{days: map[string][]byte{}}
	r := analyticsRouter(t, db, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/internal/oa/account":
			_, _ = io.WriteString(w, `{"code":200,"data":{"component_appid":"private","binding":"101","verified":true,"func_ids":[2]}}`)
		case "/api/v1/internal/oa/authorizer-token":
			_, _ = io.WriteString(w, `{"code":200,"data":{"access_token":"private"}}`)
		case "/datacube/getusersummary":
			_, _ = io.WriteString(w, `{"errcode":61007,"errmsg":"private"}`)
		default:
			t.Error(r.URL.Path)
		}
	})
	days := requestStats(t, r, strings.Replace(statsRequest, "}", `,"refresh":true}`, 1))
	row := days["2026-06-01/fans"]
	if row.State != "blocked" || row.Code != 61007 {
		t.Fatalf("got %+v", row)
	}
}
func TestAnalyticsFansAlone(t *testing.T) {
	db := &analyticsDB{days: map[string][]byte{}}
	var batches atomic.Int32
	r := analyticsRouter(t, db, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/internal/oa/account":
			_, _ = io.WriteString(w, `{"code":200,"data":{"component_appid":"private","binding":"101","verified":true,"func_ids":[2]}}`)
		case "/datacube/getusersummary":
			batches.Add(1)
			var q map[string]string
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
				t.Error(err)
			}
			switch q["begin_date"] + "/" + q["end_date"] {
			case "2026-06-01/2026-06-07":
				_, _ = io.WriteString(w, `{"list":[{"ref_date":"2026-06-01","user_source":0,"new_user":10,"cancel_user":2,"openid":"private"},{"ref_date":"2026-06-01","user_source":17,"new_user":5,"cancel_user":0},{"ref_date":"2026-06-02","user_source":0,"new_user":0}]}`)
			case "2026-06-08/2026-06-08":
				_, _ = io.WriteString(w, `{"errcode":61503}`)
			default:
				t.Errorf("unexpected range %v", q)
			}
		default:
			t.Errorf("unexpected upstream request %s", r.URL.Path)
		}
	})
	body := strings.Replace(statsRequest, `"end":"2026-06-01"`, `"end":"2026-06-08","refresh":true`, 1)
	days := requestStats(t, r, body)
	day := days["2026-06-01/fans"]
	if day.State != "ok" || day.Values["oa_new_user"] != 15 || day.Values["oa_cancel_user"] != 2 || len(day.Groups["follow_sources"]) != 2 || days["2026-06-01/oa"].State != "blocked" {
		t.Fatal(days)
	}
	zero := days["2026-06-02/fans"]
	if value, ok := zero.Values["oa_new_user"]; !ok || value != 0 || len(zero.Values) != 1 {
		t.Fatal(zero)
	}
	if days["2026-06-03/fans"].State != "empty" || days["2026-06-08/fans"].State != "delayed" {
		t.Fatal(days)
	}
	cached := requestStats(t, r, statsRequest)
	if batches.Load() != 2 || cached["2026-06-01/fans"].Values["oa_new_user"] != 15 {
		t.Fatal(batches.Load(), cached)
	}
}

func TestAnalyticsArticleRankingAndPartialFailure(t *testing.T) {
	db := &analyticsDB{days: map[string][]byte{"2026-06-01": []byte(`{"Summary":{"read_user":900},"Trend":{"9":{"read_user":25}}}`)}}
	r := analyticsRouter(t, db, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/internal/oa/account":
			_, _ = io.WriteString(w, `{"code":200,"data":{"component_appid":"private","binding":"101","verified":true,"func_ids":[2,7]}}`)
		case "/datacube/getusersummary":
			_, _ = io.WriteString(w, `{"errcode":-1}`)
		case "/datacube/getbizsummary":
			_, _ = io.WriteString(w, `{"list":[],"is_delay":"true"}`)
		case "/datacube/getarticletotaldetail":
			_, _ = io.WriteString(w, `{"list":[{"msgid":"9","title":"甲","ref_date":"2026-06-01","detail_list":[{"stat_date":"2026-06-03","read_user":25}]},{"msgid":"10","title":"乙","ref_date":"2026-06-01","detail_list":[{"stat_date":"2026-06-30","read_user":90,"share_user":1,"read_finish_rate":0.5},{"stat_date":"2026-06-01","read_user":15},{"stat_date":"2026-07-01","read_user":190}]}]}`)
		default:
			t.Errorf("unexpected upstream request %s", r.URL.Path)
		}
	})
	days := requestStats(t, r, strings.Replace(statsRequest, "}", `,"refresh":true}`, 1))
	rows := days["2026-06-01/articles"].Groups["articles"]
	if days["2026-06-01/oa"].State != "delayed" || days["2026-06-01/fans"].State != "error" || len(rows) != 2 || rows[0].ID != "10" || rows[0].Values["read"] != 90 || rows[0].Values["share"] != 1 || rows[0].Values["finish"] != 0.5 || rows[0].Labels["stat_date"] != "2026-06-30" || rows[0].Labels["date"] != "2026-06-01" {
		t.Fatal(days)
	}
	saved := string(db.days["2026-06-01"])
	if !strings.Contains(saved, `"read_user":900`) || !strings.Contains(saved, `"Trend":{"9":{"read_user":25}}`) {
		t.Fatal("lost confirmed statistics", saved)
	}
}

func TestAnalyticsRebindDuringRefresh(t *testing.T) {
	db := &analyticsDB{days: map[string][]byte{}}
	var moved atomic.Bool
	r := analyticsRouter(t, db, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/datacube/getusersummary" {
			moved.Store(true)
			_, _ = io.WriteString(w, `{"list":[{"ref_date":"2026-06-01","user_source":1,"new_user":10}]}`)
		} else if moved.Load() {
			_, _ = io.WriteString(w, `{"code":403}`)
		} else {
			_, _ = io.WriteString(w, `{"code":200,"data":{"component_appid":"private","binding":"101","verified":true,"func_ids":[2]}}`)
		}
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, analyticsRequest(t, strings.Replace(statsRequest, "}", `,"refresh":true}`, 1)))
	if w.Code != 403 || w.Body.Len() != 0 || len(db.days) != 0 {
		t.Fatal(w.Code, w.Body, db.days)
	}
}

func TestAnalyticsFailurePreservesDelayAndChecksOnlyRequestedDates(t *testing.T) {
	db := &analyticsDB{days: map[string][]byte{
		"2026-06-01": []byte(`{"Summary":{"read_user":900},"SummaryDelay":true,"Articles":{"9":{"msgid":"9","date":"2026-06-01","title":"private","total":{"stat_date":"2026-06-02","read_user":25}}}}`),
	}}
	r := analyticsRouter(t, db, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/internal/oa/account":
			_, _ = io.WriteString(w, `{"code":200,"data":{"component_appid":"private","binding":"101","verified":true,"func_ids":[7]}}`)
		case "/datacube/getbizsummary":
			_, _ = io.WriteString(w, `{"errcode":-1}`)
		case "/datacube/getarticletotaldetail":
			_, _ = io.WriteString(w, `{"list":[]}`)
		default:
			t.Errorf("unexpected upstream request %s", r.URL.Path)
		}
	})
	days := requestStats(t, r, strings.Replace(statsRequest, "}", `,"refresh":true}`, 1))
	if days["2026-06-01/oa"].State != "error" || days["2026-06-01/articles"].State != "delayed" {
		t.Fatal(days)
	}
	cached := requestStats(t, r, statsRequest)
	if cached["2026-06-01/oa"].State != "delayed" || cached["2026-06-01/articles"].State != "delayed" {
		t.Fatal(cached)
	}
	if db.begin != "2026-06-01" || db.end != "2026-06-01" || db.errorChanged {
		t.Fatal("unrelated cache or report error touched", db)
	}
}

func TestAnalyticsIncompleteFollowersAndPermissionRevocation(t *testing.T) {
	db := &analyticsDB{days: map[string][]byte{}}
	var checked atomic.Int32
	r := analyticsRouter(t, db, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/internal/oa/account":
			ids := "[2,7]"
			if checked.Add(1) > 1 {
				ids = "[2]"
			}
			_, _ = fmt.Fprintf(w, `{"code":200,"data":{"component_appid":"private","binding":"101","verified":true,"func_ids":%s}}`, ids)
		case "/datacube/getusersummary":
			_, _ = io.WriteString(w, `{"list":[{"ref_date":"2026-06-01","user_source":1,"new_user":3,"cancel_user":10},{"ref_date":"2026-06-01","user_source":17,"new_user":5}]}`)
		case "/datacube/getbizsummary":
			_, _ = io.WriteString(w, `{"list":[{"ref_date":"2026-06-01","detail":{"read_user":123}}]}`)
		case "/datacube/getarticletotaldetail":
			_, _ = io.WriteString(w, `{"list":[]}`)
		default:
			t.Errorf("unexpected upstream request %s", r.URL.Path)
		}
	})
	days := requestStats(t, r, strings.Replace(statsRequest, "}", `,"refresh":true}`, 1))
	fans := days["2026-06-01/fans"]
	if len(fans.Values) != 1 || fans.Values["oa_new_user"] != 8 || days["2026-06-01/oa"].State != "blocked" || strings.Contains(string(db.days["2026-06-01"]), "123") {
		t.Fatal(days)
	}
}

type refreshFailureTokens struct {
	issued         bool
	failInvalidate bool
}

func (p *refreshFailureTokens) Token(context.Context, string) (string, error) {
	if p.issued {
		return "", provider.ErrUnavailable
	}
	p.issued = true
	return "test", nil
}

func (p *refreshFailureTokens) Invalidate(context.Context, string) error {
	if p.failInvalidate {
		return provider.ErrUnavailable
	}
	return nil
}

func TestAnalyticsTokenRefreshFailureKeepsEarlierCategories(t *testing.T) {
	for _, failInvalidate := range []bool{true, false} {
		t.Run(fmt.Sprintf("invalidateFailure=%t", failInvalidate), func(t *testing.T) {
			db := &analyticsDB{days: map[string][]byte{}}
			r := analyticsRouterWithTokens(t, db, &refreshFailureTokens{failInvalidate: failInvalidate}, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/internal/oa/account":
					_, _ = io.WriteString(w, `{"code":200,"data":{"component_appid":"private","binding":"101","verified":true,"func_ids":[2,7]}}`)
				case "/datacube/getusersummary":
					_, _ = io.WriteString(w, `{"list":[{"ref_date":"2026-06-01","user_source":1,"new_user":3,"cancel_user":0}]}`)
				case "/datacube/getbizsummary":
					_, _ = io.WriteString(w, `{"list":[{"ref_date":"2026-06-01","detail":{"read_user":19}}]}`)
				case "/datacube/getarticletotaldetail":
					_, _ = io.WriteString(w, `{"errcode":42001}`)
				default:
					t.Errorf("unexpected upstream request %s", r.URL.Path)
				}
			})
			days := requestStats(t, r, strings.Replace(statsRequest, "}", `,"refresh":true}`, 1))
			if days["2026-06-01/articles"].State != "error" {
				t.Fatal(days)
			}
			for _, result := range []map[string]statsRow{days, requestStats(t, r, statsRequest)} {
				if result["2026-06-01/oa"].Values["oa_read_daily_avg"] != 19 || result["2026-06-01/fans"].Values["oa_new_user"] != 3 {
					t.Fatal(result)
				}
			}
		})
	}
}

func TestAnalyticsEmptyDetailsPreserveConfirmedMetrics(t *testing.T) {
	const prior = `{"Summary":{"read_user":900},"Articles":{"9":{"msgid":"9","date":"2026-06-01","title":"甲","total":{"stat_date":"2026-06-02","read_user":25}}}}`
	for _, tc := range []struct{ name, cache, detail string }{
		{"firstMissing", "{}", ""},
		{"missing", prior, ""},
		{"emptySameDay", prior, `,"detail_list":[{"stat_date":"2026-06-02"}]`},
		{"emptyLatest", prior, `,"detail_list":[{"stat_date":"2026-06-03"},{"stat_date":"2026-06-01","read_user":10}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &analyticsDB{days: map[string][]byte{"2026-06-01": []byte(tc.cache)}}
			r := analyticsRouter(t, db, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/internal/oa/account":
					_, _ = io.WriteString(w, `{"code":200,"data":{"component_appid":"private","binding":"101","verified":true,"func_ids":[7]}}`)
				case "/datacube/getbizsummary":
					_, _ = io.WriteString(w, `{"list":[{"ref_date":"2026-06-01","detail":{}}]}`)
				case "/datacube/getarticletotaldetail":
					_, _ = fmt.Fprintf(w, `{"list":[{"msgid":"9","ref_date":"2026-06-01"%s}]}`, tc.detail)
				default:
					t.Errorf("unexpected upstream request %s", r.URL.Path)
				}
			})
			days := requestStats(t, r, strings.Replace(statsRequest, "}", `,"refresh":true}`, 1))
			for _, result := range []map[string]statsRow{days, requestStats(t, r, statsRequest)} {
				if result["2026-06-01/articles"].State != "delayed" || len(result["2026-06-01/articles"].Groups) > 0 {
					t.Error(result)
				}
				if tc.cache == prior && result["2026-06-01/oa"].State != "delayed" {
					t.Error(result)
				}
			}
			saved := string(db.days["2026-06-01"])
			if tc.cache == prior && (!strings.Contains(saved, `"read_user":900`) || !strings.Contains(saved, `"read_user":25`)) {
				t.Error("confirmed metrics lost", saved)
			}
		})
	}
}

func TestAnalyticsReportShowsExportArticleDelay(t *testing.T) {
	date := time.Now().In(time.FixedZone("UTC+8", 8*3600)).AddDate(0, 0, -1).Format(time.DateOnly)
	db := sql.OpenDB(&analyticsDB{days: map[string][]byte{date: []byte(`{"ArticleDelay":true,"Delayed":false,"SummaryDelay":false}`)}})
	t.Cleanup(func() { _ = db.Close() })
	svc := officialcontent.New(officialcontent.Deps{Jobs: officialcontent.NewRepository(db, nil)})
	ctx := provider.WithAccess(t.Context(), provider.Access{Binding: "101", Verified: true, FuncIDs: []int{7}})
	report, err := svc.Analytics(ctx, officialcontent.Scope{TenantID: 7, AppID: "wxOA"})
	if err != nil || !report.Delayed {
		t.Fatal(err, report)
	}
}
