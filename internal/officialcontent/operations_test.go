package officialcontent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func TestOperationsScope(t *testing.T) {
	s, a := platformDraftFixture(t)
	db, ctx := s.Jobs.db, t.Context()
	t.Cleanup(func() {
		for _, table := range []string{"official_topic", "official_content_plan", "official_analytics_day"} {
			testdb.Exec(t, db, "DELETE FROM "+table+" WHERE tenant_id=?", a.TenantID)
		}
	})
	scope := TopicScope{TenantID: a.TenantID, UserID: 1, Bindings: map[string]string{a.AppID: "secret", "other": "hidden"}}
	topic, err := s.SaveTopic(ctx, scope, 0, TopicInput{Title: "A/B", Notes: "private", Plans: []PlanInput{{AppID: a.AppID}}})
	if err != nil {
		t.Fatal(err)
	}
	testdb.Exec(t, db, "INSERT INTO official_content_plan(id,tenant_id,topic_id,appid,ownership_binding) VALUES(-923,?,?,?,?)", a.TenantID, topic.ID, "other", "hidden")
	p, err := s.StartPlan(ctx, scope, topic.Plans[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.CreatePlatformDraft(ctx, a, []PlatformArticle{{Title: "原生", Content: "private"}, {Title: "次条"}})
	if err != nil {
		t.Fatal(err)
	}
	j := PublishJob{tenantID: a.TenantID, appID: a.AppID, Status: "partial", SubmittedAt: time.Now(), private: taskData{Binding: "secret", Sending: []string{"private"}}, Articles: []wxopen.OfficialArticle{{"title": json.RawMessage(`"真实任务"`)}}}
	if err = s.Jobs.create(ctx, &j); err != nil {
		t.Fatal(err)
	}
	both, err := s.Overview(ctx, scope, []string{"oa.content.manage"})
	if err != nil || len(both.Topics) != 1 || !both.Topics[0].CanManage || len(both.Plans) != 2 || len(both.Drafts) != 2 || len(both.Jobs) != 1 || both.Jobs[0].Title != "真实任务" {
		t.Fatal(both, err)
	}
	delete(scope.Bindings, "other")
	scope.UserID = 2
	one, err := s.Overview(ctx, scope, []string{"oa.content.manage"})
	raw, _ := json.Marshal(one)
	if err != nil || len(one.Plans) != 1 || len(one.Drafts) != 2 || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "other") {
		t.Fatal(string(raw), err)
	}
	ref, err := s.DraftTopic(ctx, scope, a.AppID, p.DraftID)
	if err != nil || ref.Topic.Notes != "private" || len(ref.Topic.Plans) != 1 {
		t.Fatal(ref, err)
	}
	scope.Bindings[a.AppID] = "new"
	rebound, err := s.Overview(ctx, scope, []string{"oa.content.manage"})
	if err != nil || len(rebound.Jobs) != 0 || len(rebound.Topics) != 0 || len(rebound.Plans) != 0 || len(rebound.Drafts) != 1 || rebound.Drafts[0].ID != old.ID || rebound.Drafts[0].Count != 2 {
		t.Fatal(rebound, err)
	}
	if _, err = s.DraftTopic(ctx, scope, a.AppID, p.DraftID); err != ErrNotFound {
		t.Fatal(err)
	}
	viewer, err := s.Overview(ctx, scope, nil)
	if err != nil || len(viewer.Drafts) != 0 {
		t.Fatal(viewer, err)
	}
	today := time.Now().In(statsZone).AddDate(0, 0, -1).Format(time.DateOnly)
	testdb.Exec(t, db, `INSERT INTO official_analytics_day(id,tenant_id,appid,ownership_binding,ref_date,payload) VALUES(-637,?,?,?,?,'{"Delayed":true,"ArticleDelay":false,"Articles":{"1":{"title":"原生","msgid":"1","total":{"read_user":0}}}}')`, a.TenantID, a.AppID, "new", today)
	metrics, err := s.Performance(ctx, scope)
	if err != nil || len(metrics) != 1 || metrics[0].Read == nil || *metrics[0].Read != 0 || metrics[0].Share != nil {
		t.Fatal(metrics, err)
	}
	// Older snapshots do not have an independent article delay flag.
	testdb.Exec(t, db, `UPDATE official_analytics_day SET payload=JSON_REMOVE(payload,'$.ArticleDelay') WHERE tenant_id=? AND id=-637`, a.TenantID)
	metrics, err = s.Performance(ctx, scope)
	if err != nil || len(metrics) != 1 || metrics[0].Read != nil {
		t.Fatal(metrics, err)
	}
}
