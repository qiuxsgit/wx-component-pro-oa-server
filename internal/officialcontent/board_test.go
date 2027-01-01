package officialcontent

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/testdb"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func TestBoardAccount(t *testing.T) {
	var s Service
	_, err := s.SaveTopic(t.Context(), TopicScope{}, 0, TopicInput{Title: "旧请求", Plans: []PlanInput{{AppID: "a"}, {AppID: "b"}}})
	var invalid InputError
	if !errors.As(err, &invalid) {
		t.Fatal(err)
	}
	_, err = s.Board(t.Context(), Scope{}, BoardQuery{Lane: "topics"})
	if !errors.Is(err, provider.ErrForbidden) {
		t.Fatal(err)
	}
}
func TestBoardPage(t *testing.T) {
	s, a := platformDraftFixture(t)
	ctx := provider.WithAccess(t.Context(), provider.Access{TenantID: a.TenantID, AppID: a.AppID, Binding: "now", UserID: 1, Permissions: []string{"oa.content.manage"}})
	for range 16 {
		if _, err := s.CreatePlatformDraft(ctx, a, []PlatformArticle{{Title: "测试"}}); err != nil {
			t.Fatal(err)
		}
	}
	p, err := s.Board(ctx, a, BoardQuery{Lane: "writing"})
	if err != nil || len(p.Items) != 15 || p.Total != 16 || p.Next == "" {
		t.Fatal(p, err)
	}
	last, err := s.Board(ctx, a, BoardQuery{Lane: "writing", Cursor: p.Next})
	if err != nil || len(last.Items) != 1 || last.Next != "" || last.Items[0].ID == p.Items[14].ID {
		t.Fatal(last, err)
	}
}

func TestBoardStatus(t *testing.T) {
	s, a := platformDraftFixture(t)
	access := provider.Access{TenantID: a.TenantID, AppID: a.AppID, Binding: "current", UserID: 1, Permissions: []string{"oa.content.manage"}}
	ctx := provider.WithAccess(t.Context(), access)
	scope := TopicScope{TenantID: a.TenantID, UserID: 1, Bindings: map[string]string{a.AppID: "current"}, Account: a.AppID}
	t.Cleanup(func() {
		for _, table := range []string{"official_topic", "official_content_plan"} {
			testdb.Exec(t, s.Jobs.db, "DELETE FROM "+table+" WHERE tenant_id=?", a.TenantID)
		}
	})
	topic, err := s.SaveTopic(ctx, scope, 0, TopicInput{Title: "看板", Plans: []PlanInput{{AppID: a.AppID}}})
	if err != nil {
		t.Fatal(err)
	}
	check := func(lane string, total int) {
		t.Helper()
		page, e := s.Board(ctx, a, BoardQuery{Lane: lane})
		if e != nil || page.Total != total || len(page.Items) != total {
			t.Fatalf("%s: %#v %v", lane, page, e)
		}
	}
	check("topics", 1)
	p, err := s.StartPlan(ctx, scope, topic.Plans[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	check("topics", 0)
	check("writing", 1)
	now := time.Now().UTC()
	for _, status := range []string{"succeeded", "pending", "failed", "canceled"} {
		j := PublishJob{tenantID: a.TenantID, appID: a.AppID, Status: status, SubmittedAt: now, private: taskData{Binding: access.Binding}, Articles: []wxopen.OfficialArticle{{"title": json.RawMessage(`"封面"`)}}}
		if status == "pending" {
			j.ScheduledAt = &now
		}
		if err = s.Jobs.create(ctx, &j); err != nil {
			t.Fatal(err)
		}
	}
	check("scheduled", 1)
	check("completed", 1)
	check("writing", 2)
	access.Permissions = nil
	ctx = provider.WithAccess(t.Context(), access)
	check("writing", 1)
	check("topics", 0)
	access.Binding = "changed"
	access.Permissions = []string{"oa.content.manage"}
	ctx = provider.WithAccess(t.Context(), access)
	check("writing", 0)
	check("completed", 0)
	check("scheduled", 0)
	if _, err = s.GetPlatformDraft(ctx, a, p.DraftID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestBoardLease(t *testing.T) {
	s, a := platformDraftFixture(t)
	ctx := provider.WithAccess(t.Context(), provider.Access{TenantID: a.TenantID, AppID: a.AppID, Binding: "current", UserID: 1, Permissions: []string{"oa.publish"}})
	past := time.Now().UTC().Add(-2 * publishLease)
	j := PublishJob{tenantID: a.TenantID, appID: a.AppID, Status: "submitting", SubmittedAt: time.Now().UTC(), private: taskData{Binding: "current", NextAt: &past}}
	if err := s.Jobs.create(ctx, &j); err != nil {
		t.Fatal(err)
	}
	p, err := s.Board(ctx, a, BoardQuery{Lane: "writing"})
	if err != nil || len(p.Items) != 1 || p.Items[0].Status != "unknown" {
		t.Fatal(p, err)
	}
}

func TestBoardDraftConflict(t *testing.T) {
	s, a := platformDraftFixture(t)
	access := provider.Access{TenantID: a.TenantID, AppID: a.AppID, Binding: "current", UserID: 1, Permissions: []string{"oa.content.manage"}}
	ctx := provider.WithAccess(t.Context(), access)
	d, err := s.CreatePlatformDraft(ctx, a, []PlatformArticle{{Title: "推送结果未知"}})
	if err != nil {
		t.Fatal(err)
	}
	testdb.Exec(t, s.Jobs.db, "UPDATE official_platform_draft SET wechat_state='unknown' WHERE id=?", d.ID)
	page, err := s.Board(ctx, a, BoardQuery{Lane: "writing"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Status != "unknown" {
		t.Fatal(page, err)
	}
}
