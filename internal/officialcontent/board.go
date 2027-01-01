package officialcontent

import (
	"context"
	"slices"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

type BoardQuery struct{ Lane, Q, Cursor string }
type BoardPage struct {
	Items []BoardItem `json:"items"`
	Total int         `json:"total"`
	Next  string      `json:"next_cursor,omitempty"`
}
type BoardItem struct {
	Mode        string    `json:"mode,omitempty"`
	ID          int64     `json:"id,string"`
	Kind        string    `json:"kind"`
	Title       string    `json:"title"`
	Count       int       `json:"count"`
	Updated     time.Time `json:"updated_at"`
	Status      string    `json:"status"`
	Scheduled   string    `json:"scheduled_at,omitempty"`
	PlanID      int64     `json:"plan_id,string,omitempty"`
	PlanVersion int64     `json:"plan_version,string,omitempty"`
	PlanDate    string    `json:"plan_date,omitempty"`
	TopicID     int64     `json:"topic_id,string,omitempty"`
	Cover       string    `json:"cover_asset_id,omitempty"`
	Thumb       string    `json:"thumb_media_id,omitempty"`
	ThumbURL    string    `json:"thumb_url,omitempty"`
}

// All projections share the same order. Only summaries leave SQL, never article bodies or recipients.
const boardTopics = `SELECT t.id,'topic' kind,t.title,t.updated_at changed,1 cnt,'topic' state,'' scheduled,
 p.id plan_id,p.version plan_version,COALESCE(CAST(p.plan_date AS CHAR),'') plan_date,t.id topic_id,
 '' cover,'' thumb,'' thumb_url,'' delivery_mode,'' next_at
 FROM official_content_plan p JOIN official_topic t ON t.tenant_id=p.tenant_id AND t.id=p.topic_id
 WHERE p.tenant_id=? AND p.appid=? AND p.ownership_binding=? AND p.draft_id IS NULL AND INSTR(LOWER(t.title),?)>0`

const boardDrafts = `SELECT d.id,'draft' kind,COALESCE(d.articles->>'$[0].title','') title,d.updated_at changed,
 JSON_LENGTH(d.articles) cnt,` + currentArticleState + ` state,'' scheduled,
 COALESCE(p.id,0) plan_id,COALESCE(p.version,0) plan_version,COALESCE(CAST(p.plan_date AS CHAR),'') plan_date,COALESCE(p.topic_id,0) topic_id,
 COALESCE(d.articles->>'$[0].cover_asset_id','') cover,COALESCE(d.articles->>'$[0].thumb_media_id','') thumb,'' thumb_url,'' delivery_mode,'' next_at
 FROM official_platform_draft d LEFT JOIN official_content_plan p ON p.draft_id=d.id
 LEFT JOIN official_topic t ON t.id=p.topic_id AND t.tenant_id=p.tenant_id
 WHERE d.tenant_id=? AND d.appid=? AND (p.id IS NULL OR (p.tenant_id=d.tenant_id AND p.appid=d.appid AND p.ownership_binding=?))
 AND (d.publish_job_id=0 OR (d.version<>d.pushed_version AND d.wechat_state IN ('published','publish_failed'))
 OR NOT EXISTS(SELECT 1 FROM official_publish_job j WHERE j.id=d.publish_job_id AND j.status<>'canceled'))
 AND (JSON_SEARCH(d.articles,'one',?,'!','$[*].title') IS NOT NULL OR INSTR(LOWER(COALESCE(t.title,'')),?)>0)`

const boardJobs = `SELECT j.id,'job' kind,COALESCE(j.payload->>'$.articles[0].title','') title,j.submitted_at changed,
 COALESCE(JSON_LENGTH(j.payload,'$.articles'),0) cnt,j.status state,COALESCE(j.payload->>'$.scheduled_at','') scheduled,
 0 plan_id,0 plan_version,'' plan_date,0 topic_id,
 COALESCE(d.articles->>'$[0].cover_asset_id','') cover,COALESCE(j.payload->>'$.articles[0].thumb_media_id','') thumb,
 COALESCE(j.payload->>'$.articles[0].thumb_url','') thumb_url,COALESCE(j.payload->>'$.mode','') delivery_mode,COALESCE(j.payload->>'$._task.NextAt','') next_at
 FROM official_publish_job j LEFT JOIN official_platform_draft d ON d.id=CAST(j.payload->>'$.platform_draft_id' AS SIGNED)
 AND d.tenant_id=j.tenant_id AND d.appid=j.appid AND CAST(d.version AS CHAR)=j.payload->>'$.platform_revision'
 WHERE j.tenant_id=? AND j.appid=? AND COALESCE(j.payload->>'$._task.Binding','') IN ('',?)
 AND NOT EXISTS (SELECT 1 FROM official_content_plan p WHERE p.draft_id=CAST(j.payload->>'$.platform_draft_id' AS SIGNED) AND p.ownership_binding<>?)
 AND (?='' OR JSON_SEARCH(j.payload,'one',?,'!','$.articles[*].title') IS NOT NULL) AND `
const scheduledJob = "(j.status='pending' AND j.payload->>'$.scheduled_at' IS NOT NULL AND j.payload->>'$.executed_at' IS NULL)"
const boardLimit = 15

func (s *Service) Board(ctx context.Context, scope Scope, q BoardQuery) (BoardPage, error) {
	out := BoardPage{Items: []BoardItem{}}
	a := provider.Current(ctx)
	if a.Binding == "" || a.TenantID != scope.TenantID || a.AppID != scope.AppID {
		return out, provider.ErrForbidden
	}
	edit := slices.Contains(a.Permissions, "oa.content.manage")
	term := strings.ToLower(strings.TrimSpace(q.Q))
	match := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(term) + "%"
	args := []any{a.TenantID, a.AppID, a.Binding, a.Binding, term, match}
	var projection string
	switch q.Lane {
	case "topics":
		if !edit {
			return out, nil
		}
		projection = boardTopics
		args = []any{a.TenantID, a.AppID, a.Binding, term}
	case "writing":
		projection = boardJobs + "j.status NOT IN ('canceled','succeeded') AND NOT " + scheduledJob
		if edit {
			projection += " UNION ALL " + boardDrafts
			args = append(args, a.TenantID, a.AppID, a.Binding, match, term)
		}
	case "scheduled":
		projection = boardJobs + scheduledJob
	case "completed":
		projection = boardJobs + "j.status='succeeded'"
	default:
		return out, InputError("未知看板分栏")
	}
	// The tie-breaker includes kind because task and draft IDs are allocated separately.
	query := `WITH cards AS (` + projection + `), numbered AS (
 SELECT cards.*,COUNT(*) OVER() total,CONCAT(DATE_FORMAT(changed,'%Y%m%d%H%i%s%f'),kind,LPAD(id,20,'0')) page_key FROM cards)
 SELECT id,kind,title,changed,cnt,state,scheduled,plan_id,plan_version,plan_date,topic_id,cover,thumb,thumb_url,delivery_mode,next_at,total,page_key
 FROM numbered WHERE ?='' OR page_key<? ORDER BY page_key DESC LIMIT ?`
	rows, err := s.Jobs.db.QueryContext(ctx, query, append(args, q.Cursor, q.Cursor, boardLimit+1)...)
	if err != nil {
		return out, err
	}
	defer rows.Close() //nolint:errcheck // Checked at return.
	var cursor string
	for rows.Next() {
		if len(out.Items) == boardLimit {
			out.Next = cursor
			break
		}
		var x BoardItem
		var nextAt string
		if err = rows.Scan(&x.ID, &x.Kind, &x.Title, &x.Updated, &x.Count, &x.Status, &x.Scheduled, &x.PlanID, &x.PlanVersion, &x.PlanDate, &x.TopicID, &x.Cover, &x.Thumb, &x.ThumbURL, &x.Mode, &nextAt, &out.Total, &cursor); err != nil {
			return out, err
		}
		if x.Status == "submitting" {
			job := PublishJob{SubmittedAt: x.Updated}
			if t, e := time.Parse(time.RFC3339Nano, nextAt); e == nil {
				job.private.NextAt = &t
			}
			if job.leaseExpired() {
				x.Status = "unknown"
			}
		}
		if !edit {
			x.Cover = ""
		}
		out.Items = append(out.Items, x)
	}
	return out, rows.Err()
}
