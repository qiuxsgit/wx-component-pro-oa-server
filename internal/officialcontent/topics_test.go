package officialcontent

import (
	"errors"
	"sync"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
)

func TestTopicVisibility(t *testing.T) {
	topic := Topic{CreatorID: 1, Plans: []ContentPlan{{AppID: "a", Binding: "old"}, {AppID: "b", Binding: "now"}}}
	for _, tc := range []struct {
		uid     int64
		app     string
		visible bool
		count   int
	}{
		{1, "a", true, 0}, {2, "a", false, 0}, {3, "b", true, 1},
	} {
		got, ok := topic.VisibleTo(TopicScope{UserID: tc.uid, Bindings: map[string]string{tc.app: "now"}})
		if ok != tc.visible || len(got.Plans) != tc.count {
			t.Fatal(tc, got, ok)
		}
	}
}

func TestTopicAssignments(t *testing.T) {
	s, scope := platformDraftFixture(t)
	ctx := t.Context()
	db := s.Jobs.db
	t.Cleanup(func() {
		testdb.Exec(t, db, "DELETE FROM official_content_plan WHERE tenant_id=?", scope.TenantID)
		testdb.Exec(t, db, "DELETE FROM official_topic WHERE tenant_id=?", scope.TenantID)
	})
	owner := TopicScope{TenantID: scope.TenantID, UserID: 1, Bindings: map[string]string{"a": "1", "b": "2"}}
	a := TopicScope{TenantID: scope.TenantID, UserID: 2, Bindings: map[string]string{"a": "1"}}
	b := TopicScope{TenantID: scope.TenantID, UserID: 3, Bindings: map[string]string{"b": "2"}}
	input := TopicInput{Title: "日出", Notes: "共享资料", Links: []string{"https://example.com"}}
	topic, err := s.SaveTopic(ctx, owner, 0, input)
	if err != nil {
		t.Fatal(err)
	}
	input.Version = topic.Version
	a.CanTakeOver = func(int64) (bool, error) { t.Fatal("private takeover"); return true, nil }
	if _, err = s.SaveTopic(ctx, a, topic.ID, input); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	input.Plans = []PlanInput{{AppID: "a"}, {AppID: "b"}}
	if _, err = s.SaveTopic(ctx, owner, topic.ID, input); err == nil {
		t.Fatal("shared topic accepted")
	}
	input.Plans = []PlanInput{{AppID: "a", Date: "2032-02-29"}}
	topic, err = s.SaveTopic(ctx, owner, topic.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveTopic(ctx, owner, topic.ID, input); !errors.Is(err, ErrRevision) {
		t.Fatal(err)
	}
	input.Version = topic.Version
	input.Plans = []PlanInput{{AppID: "b"}}
	if _, err = s.SaveTopic(ctx, owner, topic.ID, input); err == nil {
		t.Fatal("added second account")
	}
	// Simulate an assignment created before account-local topics.
	testdb.Exec(t, db, "INSERT INTO official_content_plan(id,tenant_id,topic_id,appid,ownership_binding) VALUES(-932,?,?,?,?)", scope.TenantID, topic.ID, "b", "2")
	av, err := s.GetTopic(ctx, a, topic.ID)
	if err != nil || len(av.Plans) != 1 || av.Plans[0].AppID != "a" || av.Notes != "共享资料" {
		t.Fatal(av, err)
	}
	bv, err := s.GetTopic(ctx, b, topic.ID)
	if err != nil || len(bv.Plans) != 1 || bv.Plans[0].AppID != "b" || len(bv.Links) != 1 {
		t.Fatal(bv, err)
	}
	p := bv.Plans[0]
	if _, err = s.StartPlan(ctx, a, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err = s.SaveTopic(ctx, b, topic.ID, input); !errors.Is(err, provider.ErrForbidden) {
		t.Fatal(err)
	}
	a.CanTakeOver = func(id int64) (bool, error) { return id == 1, nil }
	input.Plans = []PlanInput{{AppID: "b", ID: p.ID, Withdraw: true}}
	if _, err = s.SaveTopic(ctx, a, topic.ID, input); !errors.Is(err, provider.ErrForbidden) {
		t.Fatal(err)
	}
	input.Plans = []PlanInput{{AppID: "a", ID: p.ID, Withdraw: true}}
	if _, err = s.SaveTopic(ctx, a, topic.ID, input); !errors.Is(err, ErrRevision) {
		t.Fatal(err)
	}
	a.Account = "a"
	input.Plans = nil
	input.Title = "A 独立标题"
	detached, e := s.SaveTopic(ctx, a, topic.ID, input)
	if e != nil || detached.ID == topic.ID || len(detached.Plans) != 1 || detached.Plans[0].ID != av.Plans[0].ID {
		t.Fatal(detached, e)
	}
	input.Version = detached.Version
	input.Plans = []PlanInput{{AppID: "a", ID: av.Plans[0].ID, Withdraw: true}}
	edited, err := s.SaveTopic(ctx, a, detached.ID, input)
	if err != nil || len(edited.Plans) != 0 {
		t.Fatal(edited, err)
	}
	if _, err = s.StartPlan(ctx, a, av.Plans[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	ids := make([]int64, 6)
	for i := range ids {
		wg.Go(func() {
			draft, err := s.StartPlan(ctx, b, p.ID)
			if err != nil || draft.AppID != "b" {
				t.Error(draft, err)
			}
			ids[i] = draft.DraftID
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id == 0 || id != ids[0] {
			t.Fatal(ids)
		}
	}
	old := provider.WithAccess(ctx, provider.Access{Binding: "2"})
	acct := Scope{TenantID: scope.TenantID, AppID: "b"}
	d, err := s.GetPlatformDraft(old, acct, ids[0])
	if err != nil || len(d.Articles) != 1 || d.Articles[0].Title != "日出" {
		t.Fatal(d, err)
	}
	next, err := s.GetTopic(ctx, owner, topic.ID)
	if err != nil || len(next.Plans) != 1 || next.Plans[0].DraftID != d.ID {
		t.Fatal(next, err)
	}
	input.Version = next.Version
	input.Plans = []PlanInput{{AppID: "b", ID: p.ID, Withdraw: true}}
	if _, err = s.SaveTopic(ctx, owner, topic.ID, input); err == nil {
		t.Fatal("removed started plan")
	}
	b.Bindings["b"] = "new"
	if _, err = s.StartPlan(ctx, b, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	newCtx := provider.WithAccess(ctx, provider.Access{Binding: "new"})
	if _, total, err := s.ListPlatformDrafts(newCtx, acct, 0, 10); err != nil || total != 0 {
		t.Fatal(total, err)
	}
	if _, err := s.AddPlatformArticle(newCtx, acct, d.ID, d.Revision, "", PlatformArticleInput{}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err = s.GetPlatformDraft(newCtx, acct, ids[0]); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err = s.SetPlanDate(ctx, b, PlanDate{AppID: "b", DraftID: ids[0], Date: "2033-03-01"}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	legacy, err := s.CreatePlatformDraft(ctx, scope, []PlatformArticle{{Title: "独立稿"}})
	if err != nil {
		t.Fatal(err)
	}
	b.Bindings[scope.AppID] = "current"
	date := PlanDate{AppID: scope.AppID, DraftID: legacy.ID, Date: "2030-09-21"}
	plan, err := s.SetPlanDate(ctx, b, date)
	if err != nil || plan.DraftID != legacy.ID || plan.Date != date.Date {
		t.Fatal(plan, err)
	}
	if _, err = s.SetPlanDate(ctx, b, date); !errors.Is(err, ErrRevision) {
		t.Fatal(err)
	}
	date.ID, date.Version, date.Date = plan.ID, plan.Version, ""
	date.AppID = "b"
	if _, err = s.SetPlanDate(ctx, b, date); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	date.AppID = scope.AppID
	plan, err = s.SetPlanDate(ctx, b, date)
	if err != nil || plan.Date != "" || plan.Version != 2 {
		t.Fatal(plan, err)
	}
}

func TestCreatorWithoutAccounts(t *testing.T) {
	s, a := platformDraftFixture(t)
	ctx := t.Context()
	t.Cleanup(func() {
		for _, table := range []string{"official_content_plan", "official_topic"} {
			testdb.Exec(t, s.Jobs.db, "DELETE FROM "+table+" WHERE tenant_id=?", a.TenantID)
		}
	})
	owner := TopicScope{TenantID: a.TenantID, UserID: 1, Bindings: map[string]string{"hidden": "secret"}}
	shared, err := s.SaveTopic(ctx, owner, 0, TopicInput{Title: "共享", Plans: []PlanInput{{AppID: "hidden"}}})
	if err != nil {
		t.Fatal(err)
	}
	admin := owner
	admin.UserID = 2
	admin.CanTakeOver = func(int64) (bool, error) { return true, nil }
	shared, err = s.SaveTopic(ctx, admin, shared.ID, TopicInput{Title: "接管", Version: shared.Version})
	if err != nil {
		t.Fatal(err)
	}
	owner.Bindings = map[string]string{"other": "different"}
	narrowed := owner
	narrowed.Account = "other"
	if restricted, err := s.Overview(ctx, narrowed, []string{"oa.content.manage"}); err != nil || len(restricted.Topics) != 0 {
		t.Errorf("unexpected topics in account: %v %v", restricted, err)
	}
	if _, err = s.SaveTopic(ctx, owner, shared.ID, TopicInput{Title: "旁路修改", Version: shared.Version}); !errors.Is(err, provider.ErrForbidden) {
		t.Fatalf("creator retained access through another account: %v", err)
	}
	owner.Bindings = nil
	private, err := s.SaveTopic(ctx, owner, 0, TopicInput{Title: "私人"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveTopic(ctx, owner, private.ID, TopicInput{Title: "灵感", Version: private.Version}); err != nil {
		t.Fatal(err)
	}
	overview, err := s.Overview(ctx, owner, []string{"oa.content.manage"})
	if err != nil || len(overview.Topics) != 2 || len(overview.Plans) != 0 {
		t.Fatal(overview, err)
	}
	for _, topic := range overview.Topics {
		if topic.CanManage != (topic.ID == private.ID) {
			t.Error(topic)
		}
	}
	visible, err := s.GetTopic(ctx, owner, shared.ID)
	if err != nil || visible.Title != "接管" || len(visible.Plans) != 0 {
		t.Fatal(visible, err)
	}
	if _, err = s.SaveTopic(ctx, owner, shared.ID, TopicInput{Title: "覆盖", Version: visible.Version}); !errors.Is(err, provider.ErrForbidden) {
		t.Fatal("shared write", err)
	}
}
