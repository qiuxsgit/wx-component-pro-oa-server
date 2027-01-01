package officialcontent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

// TopicScope is built from a freshly verified content editor session.
type TopicScope struct {
	TenantID, UserID int64
	Account          string
	Bindings         map[string]string
	CanTakeOver      func(creatorID int64) (bool, error)
}

type Topic struct {
	multiple   bool
	shared     bool          // Includes assignments hidden from this editor.
	Manageable bool          `json:"can_manage,omitempty"`
	ID         int64         `json:"id,string"`
	CreatorID  int64         `json:"-"`
	Title      string        `json:"title"`
	Notes      string        `json:"notes"`
	Links      []string      `json:"links"`
	Version    int64         `json:"version,string"`
	Plans      []ContentPlan `json:"plans"`
}

type ContentPlan struct {
	ID      int64  `json:"id,string"`
	AppID   string `json:"appid"`
	Binding string `json:"-"`
	DraftID int64  `json:"draft_id,string,omitempty"`
	Date    string `json:"date"`
	Version int64  `json:"version,string"`
}

type TopicInput struct {
	Title   string      `json:"title"`
	Notes   string      `json:"notes"`
	Links   []string    `json:"links"`
	Version int64       `json:"version,string"`
	Plans   []PlanInput `json:"plans"`
}

type PlanInput struct {
	Withdraw bool   `json:"withdraw,omitempty"`
	AppID    string `json:"appid"`
	ID       int64  `json:"id,string,omitempty"`
	Date     string `json:"date,omitempty"`
}

type PlanDate struct {
	ID      int64  `json:"id,string,omitempty"`
	AppID   string `json:"appid"`
	DraftID int64  `json:"draft_id,string,omitempty"`
	Date    string `json:"date"`
	Version int64  `json:"version,string"`
}

// VisibleTo never exposes counts or account names from hidden assignments.
func (t Topic) VisibleTo(scope TopicScope) (Topic, bool) {
	all := t.Plans
	t.multiple = t.multiple || len(all) > 1
	t.shared = t.shared || len(all) > 0
	t.Plans = []ContentPlan{}
	for _, p := range all {
		if p.Binding != "" && scope.Bindings[p.AppID] == p.Binding {
			t.Plans = append(t.Plans, p)
		}
	}
	if (scope.Account != "" || t.CreatorID != scope.UserID) && len(t.Plans) == 0 {
		return Topic{}, false
	}
	return t, true
}

// CanManage checks takeover only after current branch visibility is known.
func (t Topic) CanManage(scope TopicScope) (bool, error) {
	if t.CreatorID == scope.UserID {
		if !t.shared && len(t.Plans) == 0 {
			return true, nil
		}
		return slices.ContainsFunc(t.Plans, func(p ContentPlan) bool { return p.Binding != "" && scope.Bindings[p.AppID] == p.Binding }), nil
	}
	visible, ok := t.VisibleTo(scope)
	if !ok || len(visible.Plans) == 0 || scope.CanTakeOver == nil {
		return false, nil
	}
	return scope.CanTakeOver(t.CreatorID)
}

const planColumns = "id,appid,ownership_binding,COALESCE(draft_id,0),COALESCE(CAST(plan_date AS CHAR),''),version"

func scanPlan(row jobScanner) (ContentPlan, error) {
	var p ContentPlan
	err := row.Scan(&p.ID, &p.AppID, &p.Binding, &p.DraftID, &p.Date, &p.Version)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return p, err
}

func readTopic(ctx context.Context, tx *sql.Tx, scope TopicScope, id int64, lock string) (Topic, error) {
	var t Topic
	var links []byte
	err := tx.QueryRowContext(ctx, "SELECT id,creator_id,title,notes,links,version FROM official_topic WHERE tenant_id=? AND id=?"+lock, scope.TenantID, id).Scan(&t.ID, &t.CreatorID, &t.Title, &t.Notes, &links, &t.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return Topic{}, ErrNotFound
	}
	if err != nil {
		return Topic{}, err
	}
	if err = json.Unmarshal(links, &t.Links); err != nil {
		return Topic{}, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+planColumns+" FROM official_content_plan WHERE tenant_id=? AND topic_id=? ORDER BY id"+lock, scope.TenantID, id)
	if err != nil {
		return Topic{}, err
	}
	defer rows.Close() //nolint:errcheck // checked below
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			return Topic{}, err
		}
		t.Plans = append(t.Plans, p)
	}
	if err := rows.Err(); err != nil {
		return Topic{}, err
	}
	visible, ok := t.VisibleTo(scope)
	if !ok {
		return Topic{}, ErrNotFound
	}
	return visible, nil
}

func (s *Service) GetTopic(ctx context.Context, scope TopicScope, id int64) (Topic, error) {
	tx, err := s.Jobs.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Topic{}, err
	}
	defer tx.Rollback() //nolint:errcheck // read-only
	topic, err := readTopic(ctx, tx, scope, id, "")
	if err == nil && scope.Account != "" {
		topic.Manageable, err = topic.CanManage(scope)
	}
	return topic, err
}

func validPlanDate(value string) bool {
	if value == "" {
		return true
	}
	d, err := time.Parse(time.DateOnly, value)
	return err == nil && d.Year() >= 1000
}

func (s *Service) SaveTopic(ctx context.Context, scope TopicScope, id int64, in TopicInput) (Topic, error) {
	if len(in.Plans) > 1 {
		return Topic{}, InputError("每个选题只能属于一个公众号")
	}
	if scope.Account != "" && id == 0 && (len(in.Plans) != 1 || in.Plans[0].AppID != scope.Account) {
		return Topic{}, InputError("请在当前公众号创建选题")
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || len(in.Title) > 1024 || len(in.Notes) > 65535 {
		return Topic{}, InputError("请检查选题标题和笔记长度")
	}
	if in.Links == nil {
		in.Links = []string{}
	}
	for _, link := range in.Links {
		u, err := url.Parse(link)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return Topic{}, InputError("请填写有效的参考链接")
		}
	}
	links, err := json.Marshal(in.Links)
	if err != nil {
		return Topic{}, err
	}
	tx, err := s.Jobs.db.BeginTx(ctx, nil)
	if err != nil {
		return Topic{}, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	var current Topic
	if id == 0 {
		id, err = s.Jobs.ids.Next(ctx, "official_topic")
		if err != nil {
			return Topic{}, err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO official_topic(id,tenant_id,creator_id,title,notes,links) VALUES(?,?,?,?,?,?)", id, scope.TenantID, scope.UserID, in.Title, in.Notes, links)
	} else {
		current, err = readTopic(ctx, tx, scope, id, " FOR UPDATE")
		if err != nil {
			return Topic{}, err
		}
		var allowed bool
		allowed, err = current.CanManage(scope)
		if err != nil {
			return Topic{}, err
		}
		if !allowed {
			return Topic{}, provider.ErrForbidden
		}
		if in.Version != current.Version {
			return Topic{}, ErrRevision
		}
		if len(in.Plans) == 1 {
			p := in.Plans[0]
			if scope.Bindings[p.AppID] == "" {
				return Topic{}, provider.ErrForbidden
			}
			if current.shared && !slices.ContainsFunc(current.Plans, func(old ContentPlan) bool { return old.ID == p.ID && old.AppID == p.AppID }) {
				return Topic{}, ErrRevision
			}
		}
		if current.multiple {
			// Legacy topics share a row. Move this account's plan, keeping its draft and schedule.
			if scope.Account == "" || len(current.Plans) != 1 {
				return Topic{}, InputError("请在具体公众号中编辑该选题")
			}
			next, e := s.Jobs.ids.Next(ctx, "official_topic")
			if e != nil {
				return Topic{}, e
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO official_topic(id,tenant_id,creator_id,title,notes,links) VALUES(?,?,?,?,?,?)", next, scope.TenantID, current.CreatorID, in.Title, in.Notes, links); err != nil {
				return Topic{}, err
			}
			if _, err = tx.ExecContext(ctx, "UPDATE official_content_plan SET topic_id=? WHERE id=? AND tenant_id=? AND topic_id=?", next, current.Plans[0].ID, scope.TenantID, id); err != nil {
				return Topic{}, err
			}
			id = next
		} else {
			_, err = tx.ExecContext(ctx, "UPDATE official_topic SET title=?,notes=?,links=?,version=version+1 WHERE id=? AND tenant_id=?", in.Title, in.Notes, links, id, scope.TenantID)
		}
	}
	if err != nil {
		return Topic{}, err
	}
	if in.Plans != nil {
		if err = s.mergePlans(ctx, tx, scope, id, current.Plans, in.Plans); err != nil {
			return Topic{}, err
		}
	}
	saved, err := readTopic(ctx, tx, scope, id, "")
	// A manager can withdraw the last assignment they could see.
	if errors.Is(err, ErrNotFound) && current.ID != 0 && len(in.Plans) == 1 && in.Plans[0].Withdraw {
		return Topic{ID: id}, tx.Commit()
	}
	if err != nil {
		return Topic{}, err
	}
	return saved, tx.Commit()
}

// Apply explicit changes only. A newly visible assignment may have been
// absent when the editor opened, without any change to the topic version.
func (s *Service) mergePlans(ctx context.Context, tx *sql.Tx, scope TopicScope, topicID int64, current []ContentPlan, plans []PlanInput) error {
	assigned := map[string]ContentPlan{}
	for _, p := range current {
		assigned[p.AppID] = p
	}
	seen := map[string]bool{}
	for _, p := range plans {
		if scope.Bindings[p.AppID] == "" {
			return provider.ErrForbidden
		}
		if seen[p.AppID] || !validPlanDate(p.Date) {
			return InputError("请检查分配账号和计划日")
		}
		seen[p.AppID] = true
		old := assigned[p.AppID]
		if old.ID != p.ID || p.Withdraw && old.ID == 0 {
			return ErrRevision
		}
		if old.ID != 0 {
			if p.Date != "" && p.Date != old.Date {
				return ErrRevision
			}
			if p.Withdraw {
				if old.DraftID != 0 {
					return InputError("已开始写作的账号无法撤回")
				}
				if _, err := tx.ExecContext(ctx, "DELETE FROM official_content_plan WHERE tenant_id=? AND id=? AND draft_id IS NULL", scope.TenantID, old.ID); err != nil {
					return err
				}
			}
			continue
		}
		id, err := s.Jobs.ids.Next(ctx, "official_content_plan")
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO official_content_plan(id,tenant_id,topic_id,appid,ownership_binding,plan_date)
 VALUES(?,?,?,?,?,NULLIF(?,''))`, id, scope.TenantID, topicID, p.AppID, scope.Bindings[p.AppID], p.Date)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) StartPlan(ctx context.Context, scope TopicScope, id int64) (ContentPlan, error) {
	tx, err := s.Jobs.db.BeginTx(ctx, nil)
	if err != nil {
		return ContentPlan{}, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	p, err := scanPlan(tx.QueryRowContext(ctx, "SELECT "+planColumns+" FROM official_content_plan WHERE tenant_id=? AND id=? AND topic_id IS NOT NULL FOR UPDATE", scope.TenantID, id))
	if err != nil {
		return ContentPlan{}, err
	}
	if p.Binding == "" || scope.Bindings[p.AppID] != p.Binding {
		return ContentPlan{}, ErrNotFound
	}
	if p.DraftID != 0 {
		return p, nil
	}
	var title string
	err = tx.QueryRowContext(ctx, `SELECT t.title FROM official_topic t JOIN official_content_plan p ON t.id=p.topic_id AND t.tenant_id=p.tenant_id WHERE p.id=?`, p.ID).Scan(&title)
	if err != nil {
		return ContentPlan{}, err
	}
	p.DraftID, err = s.insertPlatformDraft(ctx, tx, Scope{TenantID: scope.TenantID, AppID: p.AppID}, []PlatformArticle{{Title: title}})
	if err != nil {
		return ContentPlan{}, err
	}
	_, err = tx.ExecContext(ctx, "UPDATE official_content_plan SET draft_id=?,version=version+1 WHERE id=?", p.DraftID, p.ID)
	if err != nil {
		return ContentPlan{}, err
	}
	p.Version++
	return p, tx.Commit()
}

func (s *Service) SetPlanDate(ctx context.Context, scope TopicScope, in PlanDate) (ContentPlan, error) {
	binding := scope.Bindings[in.AppID]
	if binding == "" {
		return ContentPlan{}, provider.ErrForbidden
	}
	if !validPlanDate(in.Date) || in.ID < 0 || in.DraftID < 0 || in.ID == 0 && in.DraftID == 0 {
		return ContentPlan{}, InputError("请检查计划和日期")
	}
	tx, err := s.Jobs.db.BeginTx(ctx, nil)
	if err != nil {
		return ContentPlan{}, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	p := ContentPlan{ID: in.ID, AppID: in.AppID, Binding: binding, DraftID: in.DraftID}
	if in.ID != 0 {
		p, err = scanPlan(tx.QueryRowContext(ctx, "SELECT "+planColumns+" FROM official_content_plan WHERE id=? AND tenant_id=? AND appid=? AND ownership_binding=? FOR UPDATE", in.ID, scope.TenantID, in.AppID, binding))
		if err != nil {
			return ContentPlan{}, err
		}
		if in.DraftID != 0 && p.DraftID != in.DraftID {
			return ContentPlan{}, ErrNotFound
		}
	}
	if p.Version != in.Version {
		return ContentPlan{}, ErrRevision
	}
	if p.DraftID != 0 {
		var locked bool
		var state string
		err = tx.QueryRowContext(ctx, "SELECT locked,wechat_state FROM official_platform_draft WHERE tenant_id=? AND appid=? AND id=?"+draftBindingFilter+" FOR UPDATE", scope.TenantID, p.AppID, p.DraftID, binding).Scan(&locked, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return ContentPlan{}, ErrNotFound
		}
		if err != nil {
			return ContentPlan{}, err
		}
		if locked || platformPublishing(state) {
			return ContentPlan{}, ErrDraftBusy
		}
	}
	if p.ID == 0 {
		var existing string
		err = tx.QueryRowContext(ctx, "SELECT ownership_binding FROM official_content_plan WHERE draft_id=?", p.DraftID).Scan(&existing)
		if err == nil {
			if existing != binding {
				return ContentPlan{}, ErrNotFound
			}
			return ContentPlan{}, ErrRevision
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return ContentPlan{}, err
		}
		p.ID, err = s.Jobs.ids.Next(ctx, "official_content_plan")
		if err != nil {
			return ContentPlan{}, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO official_content_plan(id,tenant_id,appid,ownership_binding,draft_id,plan_date)
 VALUES(?,?,?,?,?,NULLIF(?,''))`, p.ID, scope.TenantID, p.AppID, p.Binding, p.DraftID, in.Date)
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE official_content_plan SET plan_date=NULLIF(?,''),version=version+1 WHERE id=?", in.Date, p.ID)
	}
	if err != nil {
		return ContentPlan{}, err
	}
	p.Date = in.Date
	p.Version++
	return p, tx.Commit()
}
