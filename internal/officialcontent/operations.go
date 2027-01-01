package officialcontent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

type Operations struct {
	Topics []TopicSummary `json:"topics"`
	Plans  []PlanSummary  `json:"plans"`
	Drafts []DraftSummary `json:"drafts"`
	Jobs   []JobSummary   `json:"jobs"`
}
type TopicSummary struct {
	ID        int64  `json:"id,string"`
	Title     string `json:"title"`
	CanManage bool   `json:"can_manage"`
}
type PlanSummary struct {
	ContentPlan
	TopicID int64 `json:"topic_id,string,omitempty"`
}
type DraftSummary struct {
	ID        int64     `json:"id,string"`
	AppID     string    `json:"appid"`
	Title     string    `json:"title"`
	Titles    []string  `json:"titles"`
	Count     int       `json:"count"`
	UpdatedAt time.Time `json:"updated_at"`
	Synced    bool      `json:"synced"`
	Locked    bool      `json:"locked"`
	JobID     int64     `json:"job_id,string,omitempty"`
}
type JobSummary struct {
	ID            int64      `json:"id,string"`
	AppID         string     `json:"appid"`
	DraftID       int64      `json:"draft_id,string,omitempty"`
	Title         string     `json:"title"`
	Titles        []string   `json:"titles"`
	Count         int        `json:"count"`
	Status        string     `json:"status"`
	Mode          string     `json:"mode"`
	Audience      string     `json:"audience"`
	ScheduledAt   *time.Time `json:"scheduled_at,omitempty"`
	ExecutedAt    *time.Time `json:"executed_at,omitempty"`
	SubmittedAt   time.Time  `json:"submitted_at"`
	MessageDataID string     `json:"msg_data_id,omitempty"`
	Version       int        `json:"version"`
	CanControl    bool       `json:"can_control"`
}

// Use a single snapshot so a concurrently started draft cannot appear twice.
func (s *Service) Overview(ctx context.Context, scope TopicScope, permissions []string) (Operations, error) {
	out := Operations{Topics: []TopicSummary{}, Plans: []PlanSummary{}, Drafts: []DraftSummary{}, Jobs: []JobSummary{}}
	tx, err := s.Jobs.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback() //nolint:errcheck // read-only
	edit := slices.Contains(permissions, "oa.content.manage")
	for app, binding := range scope.Bindings {
		if binding == "" {
			continue
		}
		if edit {
			if err = out.readContent(ctx, tx, scope.TenantID, app, binding); err != nil {
				return out, err
			}
		}
		access := provider.Access{TenantID: scope.TenantID, AppID: app, Binding: binding, Permissions: permissions}
		if err = out.readJobs(provider.WithAccess(ctx, access), tx, access); err != nil {
			return out, err
		}
	}
	if edit {
		err = out.readTopics(ctx, tx, scope)
	}
	return out, err
}

func (o *Operations) readContent(ctx context.Context, tx *sql.Tx, tenant int64, app, binding string) error {
	rows, err := tx.QueryContext(ctx, "SELECT "+planColumns+",COALESCE(topic_id,0) FROM official_content_plan WHERE "+statsWhere+" ORDER BY id DESC", tenant, app, binding)
	if err != nil {
		return err
	}
	defer rows.Close() //nolint:errcheck // checked below
	for rows.Next() {
		var p PlanSummary
		if err = rows.Scan(&p.ID, &p.AppID, &p.Binding, &p.DraftID, &p.Date, &p.Version, &p.TopicID); err != nil {
			return err
		}
		o.Plans = append(o.Plans, p)
	}
	if err = rows.Err(); err != nil {
		return err
	}

	rows, err = tx.QueryContext(ctx, `SELECT d.id,COALESCE(d.articles->>'$[0].title',''),COALESCE(d.articles->'$[*].title',JSON_ARRAY()),JSON_LENGTH(d.articles),
 d.updated_at,d.version=d.pushed_version AND d.wechat_state='pushed',d.locked,
 IF(d.version<>d.pushed_version AND d.wechat_state IN ('published','publish_failed'),0,d.publish_job_id)
 FROM official_platform_draft d WHERE d.tenant_id=? AND d.appid=? AND (
 NOT EXISTS (SELECT 1 FROM official_content_plan cp WHERE cp.draft_id=d.id)
 OR EXISTS (SELECT 1 FROM official_content_plan cp WHERE cp.draft_id=d.id AND cp.tenant_id=? AND cp.appid=? AND cp.ownership_binding=?))
 ORDER BY d.updated_at DESC,d.id DESC`, tenant, app, tenant, app, binding)
	if err != nil {
		return err
	}
	defer rows.Close() //nolint:errcheck // checked below
	for rows.Next() {
		d := DraftSummary{AppID: app}
		var titles []byte
		if err = rows.Scan(&d.ID, &d.Title, &titles, &d.Count, &d.UpdatedAt, &d.Synced, &d.Locked, &d.JobID); err != nil {
			return err
		}
		if err = json.Unmarshal(titles, &d.Titles); err != nil {
			return err
		}
		o.Drafts = append(o.Drafts, d)
	}
	return rows.Err()
}

func (o *Operations) readTopics(ctx context.Context, tx *sql.Tx, scope TopicScope) error {
	assigned := map[int64][]ContentPlan{}
	args := []any{scope.TenantID, scope.UserID, scope.Account}
	for _, p := range o.Plans {
		if p.TopicID == 0 {
			continue
		}
		if len(assigned[p.TopicID]) == 0 {
			args = append(args, p.TopicID)
		}
		assigned[p.TopicID] = append(assigned[p.TopicID], p.ContentPlan)
	}
	query := `SELECT id,creator_id,title,
 EXISTS(SELECT 1 FROM official_content_plan p WHERE p.tenant_id=t.tenant_id AND p.topic_id=t.id)
 FROM official_topic t WHERE tenant_id=? AND ((creator_id=? AND ?='')`
	if len(assigned) > 0 {
		query += " OR id IN (?" + strings.Repeat(",?", len(assigned)-1) + ")"
	}
	rows, err := tx.QueryContext(ctx, query+") ORDER BY updated_at DESC,id DESC", args...)
	if err != nil {
		return err
	}
	defer rows.Close() //nolint:errcheck // checked below
	var topics []Topic
	for rows.Next() {
		var t Topic
		if err = rows.Scan(&t.ID, &t.CreatorID, &t.Title, &t.shared); err != nil {
			return err
		}
		t.Plans = assigned[t.ID]
		topics = append(topics, t)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	managers := map[int64]bool{}
	for _, t := range topics {
		allowed, ok := managers[t.CreatorID]
		if !ok {
			allowed, err = t.CanManage(scope)
			if err != nil {
				return err
			}
			if t.CreatorID != scope.UserID {
				managers[t.CreatorID] = allowed
			}
		}
		o.Topics = append(o.Topics, TopicSummary{t.ID, t.Title, allowed})
	}
	return nil
}

func (o *Operations) readJobs(ctx context.Context, tx *sql.Tx, a provider.Access) error {
	// Keep article bodies and private recipient lists out of the projection.
	rows, err := tx.QueryContext(ctx, `SELECT version,JSON_REMOVE(payload,'$.articles','$._task.Sending','$._task.Audience.openids'),
 COALESCE(payload->>'$.articles[0].title',''),COALESCE(payload->'$.articles[*].title',JSON_ARRAY()),COALESCE(JSON_LENGTH(payload,'$.articles'),0)
 FROM official_publish_job WHERE tenant_id=? AND appid=? AND status<>'canceled'
 AND (payload->>'$._task.Binding' IS NULL OR payload->>'$._task.Binding' IN ('',?))
 AND NOT EXISTS (SELECT 1 FROM official_content_plan p WHERE p.draft_id=CAST(payload->>'$.platform_draft_id' AS SIGNED) AND p.ownership_binding<>?)
 ORDER BY id DESC`, a.TenantID, a.AppID, a.Binding, a.Binding)
	if err != nil {
		return err
	}
	defer rows.Close() //nolint:errcheck // checked below
	for rows.Next() {
		var raw, titles []byte
		var j PublishJob
		item := JobSummary{AppID: a.AppID}
		if err = rows.Scan(&item.Version, &raw, &item.Title, &titles, &item.Count); err != nil {
			return err
		}
		rec := taskRecord{PublishJob: &j}
		if err = json.Unmarshal(raw, &rec); err != nil {
			return err
		}
		if err = json.Unmarshal(titles, &item.Titles); err != nil {
			return err
		}
		j.private = rec.Task
		if j.Status == "submitting" && j.leaseExpired() {
			j.Status = "unknown"
		}
		item.ID, item.DraftID, item.Status, item.Mode = j.ID, j.PlatformDraftID, j.Status, j.Mode
		item.ScheduledAt, item.ExecutedAt, item.SubmittedAt = j.ScheduledAt, j.ExecutedAt, j.SubmittedAt
		item.MessageDataID, item.Audience = j.MessageDataID, j.AudienceLabel
		item.CanControl = j.Status == "pending" && j.ExecutedAt == nil && j.ScheduledAt != nil && j.permits(ctx)
		o.Jobs = append(o.Jobs, item)
	}
	return rows.Err()
}

type DraftReference struct {
	Topic *Topic       `json:"topic,omitempty"`
	Plan  *ContentPlan `json:"plan,omitempty"`
}

func (s *Service) DraftTopic(ctx context.Context, scope TopicScope, app string, id int64) (DraftReference, error) {
	var out DraftReference
	binding := scope.Bindings[app]
	if binding == "" {
		return out, ErrNotFound
	}
	tx, err := s.Jobs.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback() //nolint:errcheck // read-only
	var topicID int64
	var p ContentPlan
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(p.topic_id,0),COALESCE(p.id,0),COALESCE(CAST(p.plan_date AS CHAR),''),COALESCE(p.version,0)
 FROM official_platform_draft d LEFT JOIN official_content_plan p ON p.draft_id=d.id
 WHERE d.tenant_id=? AND d.appid=? AND d.id=? AND (p.id IS NULL OR (p.tenant_id=? AND p.appid=? AND p.ownership_binding=?))`, scope.TenantID, app, id, scope.TenantID, app, binding).Scan(&topicID, &p.ID, &p.Date, &p.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	if p.ID != 0 {
		p.AppID, p.DraftID = app, id
		out.Plan = &p
	}
	if topicID != 0 {
		t, err := readTopic(ctx, tx, scope, topicID, "")
		if err != nil {
			return DraftReference{}, err
		}
		out.Topic = &t
	}
	return out, nil
}

type PerformanceRow struct {
	AppID     string `json:"appid"`
	MsgID     string `json:"msgid"`
	Title     string `json:"title"`
	Date      string `json:"date"`
	StatDate  string `json:"stat_date"`
	Read      *int   `json:"read_user"`
	Share     *int   `json:"share_user"`
	Subscribe *int   `json:"read_subscribe_user"`
}

func (s *Service) Performance(ctx context.Context, scope TopicScope) ([]PerformanceRow, error) {
	out := []PerformanceRow{}
	end := time.Now().In(statsZone).AddDate(0, 0, -1)
	for app, binding := range scope.Bindings {
		if binding == "" {
			continue
		}
		days, _, _, err := s.statsCache(provider.WithAccess(ctx, provider.Access{Binding: binding}), Scope{TenantID: scope.TenantID, AppID: app}, end.AddDate(0, 0, -29), end)
		if err != nil {
			return nil, err
		}
		latest := map[string]PerformanceRow{}
		for date, d := range days {
			delayed := d.Delayed
			if d.ArticleDelay != nil {
				delayed = *d.ArticleDelay
			}
			for id, a := range d.Articles {
				if prev, ok := latest[id]; ok && prev.StatDate >= a.Total.Date {
					continue
				}
				row := PerformanceRow{AppID: app, MsgID: id, Title: a.Title, Date: a.Date, StatDate: a.Total.Date}
				if row.Date == "" {
					row.Date = date
				}
				if !delayed {
					row.Read, row.Share, row.Subscribe = a.Total.Read, a.Total.Share, a.Total.Subscribe
				}
				latest[id] = row
			}
		}
		for _, row := range latest {
			out = append(out, row)
		}
	}
	slices.SortFunc(out, func(a, b PerformanceRow) int {
		if a.Date != b.Date {
			return strings.Compare(b.Date, a.Date)
		}
		if a.AppID != b.AppID {
			return strings.Compare(a.AppID, b.AppID)
		}
		return strings.Compare(a.MsgID, b.MsgID)
	})
	return out, nil
}
