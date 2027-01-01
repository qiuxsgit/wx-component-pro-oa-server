package officialcontent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

// library_meta is outside the article payload and never participates in WeChat revisions.
type libraryMeta struct {
	Category string          `json:"category,omitempty"`
	Tags     []string        `json:"tags,omitempty"`
	Archived bool            `json:"archived,omitempty"`
	Stars    map[string]bool `json:"stars,omitempty"`
	Edited   int64           `json:"edited,omitempty"`
}
type LibraryTarget struct {
	DraftID   int64  `json:"draft_id,string"`
	ArticleID string `json:"article_id"`
}
type Organization struct {
	Targets  []LibraryTarget `json:"targets"`
	Action   string          `json:"action"`
	Value    bool            `json:"value"`
	Category string          `json:"category"`
	Tags     []string        `json:"tags"`
}

func (m *libraryMeta) apply(in Organization, user string) error {
	switch in.Action {
	case "favorite":
		if in.Value {
			if m.Stars == nil {
				m.Stars = map[string]bool{}
			}
			m.Stars[user] = true
		} else {
			delete(m.Stars, user)
		}
	case "archive":
		m.Archived = in.Value
	case "category":
		m.Category = strings.TrimSpace(in.Category)
		if utf8.RuneCountInString(m.Category) > 40 {
			return InputError("分类不能超过 40 个字")
		}
	case "tags", "add_tags":
		if in.Action == "tags" {
			m.Tags = nil
		}
		for _, v := range in.Tags {
			tag := strings.TrimSpace(v)
			if tag == "" || utf8.RuneCountInString(tag) > 20 {
				return InputError("标签应为 1 至 20 个字")
			}
			if !slices.Contains(m.Tags, tag) {
				m.Tags = append(m.Tags, tag)
			}
		}
		if len(m.Tags) > 30 {
			return InputError("每篇最多添加 30 个标签")
		}
	default:
		return InputError("请选择整理操作")
	}
	return nil
}

func (s *Service) Organize(ctx context.Context, scope Scope, in Organization) error {
	a := provider.Current(ctx)
	if a.UserID <= 0 || in.Action != "favorite" && !slices.Contains(a.Permissions, "oa.content.manage") {
		return provider.ErrForbidden
	}
	if len(in.Targets) == 0 || len(in.Targets) > 160 {
		return InputError("请选择本页文章")
	}
	byDraft := map[int64][]string{}
	var ids []int64
	for _, t := range in.Targets {
		if t.DraftID <= 0 || t.ArticleID == "" {
			return ErrNotFound
		}
		if byDraft[t.DraftID] == nil {
			ids = append(ids, t.DraftID)
		}
		byDraft[t.DraftID] = append(byDraft[t.DraftID], t.ArticleID)
	}
	slices.Sort(ids)
	tx, err := s.Jobs.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // No-op after commit.
	for _, id := range ids {
		var keys, raw []byte
		err = tx.QueryRowContext(ctx, `SELECT JSON_EXTRACT(articles,'$[*].id'), library_meta FROM official_platform_draft
 WHERE tenant_id=? AND appid=? AND id=?`+draftBindingFilter+" FOR UPDATE", scope.TenantID, scope.AppID, id, a.Binding).Scan(&keys, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var articles []string
		meta := map[string]libraryMeta{}
		if err = json.Unmarshal(keys, &articles); err != nil {
			return err
		}
		if len(raw) > 0 {
			if err = json.Unmarshal(raw, &meta); err != nil {
				return err
			}
		}
		for _, key := range byDraft[id] {
			if !slices.Contains(articles, key) {
				return ErrNotFound
			}
			m := meta[key]
			if err = m.apply(in, strconv.FormatInt(a.UserID, 10)); err != nil {
				return err
			}
			meta[key] = m
		}
		saved, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE official_platform_draft SET library_meta=? WHERE id=? AND tenant_id=? AND appid=?", string(saved), id, scope.TenantID, scope.AppID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type LibraryQuery struct {
	Q, View, Category, Tag, State, From, To, Order string
	Offset, Limit                                  int
}
type LibraryArticle struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Author   string   `json:"author"`
	Cover    string   `json:"cover_asset_id,omitempty"`
	Thumb    string   `json:"thumb_media_id,omitempty"`
	URL      string   `json:"article_url,omitempty"`
	Position int      `json:"position"`
	Updated  int64    `json:"updated_at"`
	Favorite bool     `json:"favorite"`
	Category string   `json:"category"`
	Tags     []string `json:"tags"`
	Snippet  string   `json:"snippet,omitempty"`
}
type LibraryGroup struct {
	ID       int64            `json:"id,string"`
	Revision int64            `json:"revision,string"`
	Count    int              `json:"count"`
	Lead     string           `json:"lead"`
	State    string           `json:"state"`
	Locked   bool             `json:"locked"`
	Articles []LibraryArticle `json:"articles"`
}
type LibraryCounts struct {
	All       int `json:"all"`
	Recent    int `json:"recent"`
	Favorites int `json:"favorites"`
	Archived  int `json:"archived"`
}
type LibraryPage struct {
	Items      []LibraryGroup `json:"items"`
	Total      int            `json:"total"`
	Counts     LibraryCounts  `json:"counts"`
	Categories []string       `json:"categories"`
	Tags       []string       `json:"tags"`
}

var libraryMarkup = regexp.MustCompile("<[^>]*>")

func librarySnippet(body, needle string) string {
	if needle == "" {
		return ""
	}
	plain := html.UnescapeString(libraryMarkup.ReplaceAllString(body, ""))
	prefix, _, ok := strings.Cut(strings.ToLower(plain), needle)
	if !ok {
		return ""
	}
	n := utf8.RuneCountInString(prefix)
	text := []rune(plain)
	return string(text[max(0, n-12):min(len(text), n+48)])
}

// Narrow the account before expanding the (at most eight) article positions.
const libraryEntries = `WITH entries AS (
 SELECT d.id,d.updated_at changed,t.pos,t.aid,
 COALESCE(JSON_EXTRACT(d.library_meta,CONCAT('$."',t.aid,'"')),JSON_OBJECT()) meta
 FROM official_platform_draft d
 JOIN JSON_TABLE(d.articles,'$[*]' COLUMNS(pos FOR ORDINALITY,aid VARCHAR(64) PATH '$.id')) t ON TRUE
 WHERE d.tenant_id=? AND d.appid=? AND NOT EXISTS (SELECT 1 FROM official_content_plan cp WHERE cp.draft_id=d.id AND cp.ownership_binding<>?)
), scoped AS (
 SELECT entries.*, COALESCE(CAST(JSON_EXTRACT(meta,'$.edited') AS SIGNED),UNIX_TIMESTAMP(changed)) edited,
 COALESCE(JSON_EXTRACT(meta,'$.archived')=TRUE,0) archived,
 COALESCE(JSON_EXTRACT(meta,?)=TRUE,0) favorite,
 COALESCE(JSON_UNQUOTE(JSON_EXTRACT(meta,'$.category')),'') category,JSON_EXTRACT(meta,'$.tags') tags
 FROM entries)`

func (p *LibraryPage) facets(ctx context.Context, tx *sql.Tx, args []any, recent int64) error {
	rows, err := tx.QueryContext(ctx, libraryEntries+`
 SELECT category,tags,SUM(NOT archived),SUM(archived),SUM(NOT archived AND edited>=?),SUM(NOT archived AND favorite)
 FROM scoped GROUP BY category,tags`, append(args, recent)...)
	if err != nil {
		return err
	}
	defer rows.Close() //nolint:errcheck // Checked below.
	cats, tags := map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var category string
		var raw []byte
		var x LibraryCounts
		if err = rows.Scan(&category, &raw, &x.All, &x.Archived, &x.Recent, &x.Favorites); err != nil {
			return err
		}
		p.Counts.All += x.All
		p.Counts.Archived += x.Archived
		p.Counts.Recent += x.Recent
		p.Counts.Favorites += x.Favorites
		if category != "" {
			cats[category] = true
		}
		if len(raw) > 0 {
			var values []string
			if err = json.Unmarshal(raw, &values); err != nil {
				return err
			}
			for _, v := range values {
				tags[v] = true
			}
		}
	}
	for v := range cats {
		p.Categories = append(p.Categories, v)
	}
	for v := range tags {
		p.Tags = append(p.Tags, v)
	}
	slices.Sort(p.Categories)
	slices.Sort(p.Tags)
	return rows.Err()
}

const currentArticleState = `IF(d.version=d.pushed_version OR d.wechat_state IN ('publishing','publish_unknown','conflict','pushing','unknown','unconfirmed','failed','partial','missing'),d.wechat_state,'')`

const libraryDetails = `, details AS (
 SELECT s.*, d.version,d.locked,JSON_LENGTH(d.articles) cnt,COALESCE(d.articles->>'$[0].title','') lead_title,
 CASE WHEN j.status='pending' AND j.payload->>'$.scheduled_at' IS NOT NULL THEN 'scheduled'
 ELSE ` + currentArticleState + ` END state,
 JSON_EXTRACT(d.articles,CONCAT('$[',s.pos-1,']')) article,
 IF(d.locked AND j.payload->>'$.platform_revision'=CAST(d.version AS CHAR),COALESCE(JSON_UNQUOTE(JSON_EXTRACT(j.payload,CONCAT('$.articles[',s.pos-1,'].article_url'))),''),'') url
 FROM scoped s JOIN official_platform_draft d ON d.id=s.id
 LEFT JOIN official_publish_job j ON j.id=d.publish_job_id AND j.tenant_id=d.tenant_id AND j.appid=d.appid
 AND COALESCE(j.payload->>'$._task.Binding','') IN ('',?)
), matched AS (
 SELECT * FROM details WHERE archived=?`

func (s *Service) ArticleLibrary(ctx context.Context, scope Scope, q LibraryQuery) (LibraryPage, error) {
	p := LibraryPage{Items: []LibraryGroup{}, Categories: []string{}, Tags: []string{}}
	if !validPlanDate(q.From) || !validPlanDate(q.To) || q.From != "" && q.To != "" && q.From > q.To {
		return p, InputError("请检查日期范围")
	}
	a := provider.Current(ctx)
	args := []any{scope.TenantID, scope.AppID, a.Binding, `$.stars."` + strconv.FormatInt(a.UserID, 10) + `"`}
	now := time.Now().In(statsZone)
	start := time.Date(now.Year(), now.Month(), now.Day()-6, 0, 0, 0, 0, statsZone).Unix()
	tx, err := s.Jobs.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return p, err
	}
	defer tx.Rollback() //nolint:errcheck // Read-only transaction.
	if err = p.facets(ctx, tx, args, start); err != nil {
		return p, err
	}
	query := libraryEntries + libraryDetails
	args = append(args, a.Binding, q.View == "archived")
	if q.View == "favorites" {
		query += " AND favorite"
	}
	if q.View == "recent" {
		query += " AND edited>=?"
		args = append(args, start)
	}
	if q.Category != "" {
		query += " AND category=?"
		args = append(args, q.Category)
	}
	if q.Tag != "" {
		query += " AND JSON_CONTAINS(tags,JSON_QUOTE(?))"
		args = append(args, q.Tag)
	}
	if q.From != "" {
		t, _ := time.ParseInLocation(time.DateOnly, q.From, statsZone)
		query += " AND edited>=?"
		args = append(args, t.Unix())
	}
	if q.To != "" {
		t, _ := time.ParseInLocation(time.DateOnly, q.To, statsZone)
		query += " AND edited<?"
		args = append(args, t.AddDate(0, 0, 1).Unix())
	}
	if q.State != "" {
		query += " AND CASE WHEN state IN ('','draft') THEN 'writing' WHEN state IN ('pushed','published','scheduled') THEN state ELSE 'attention' END=?"
		args = append(args, q.State)
	}
	needle := strings.ToLower(strings.TrimSpace(q.Q))
	if needle != "" {
		query += ` AND (INSTR(LOWER(article->>'$.title'),?)>0 OR INSTR(LOWER(article->>'$.author'),?)>0
 OR INSTR(LOWER(REGEXP_REPLACE(article->>'$.content','<[^>]*>','')),?)>0
 OR INSTR(LOWER(REGEXP_REPLACE(article->>'$.content','<[^>]*>','')),?)>0)`
		args = append(args, needle, needle, needle, html.EscapeString(needle))
	}
	dir := " DESC"
	if q.Order == "asc" {
		dir = " ASC"
	}
	order := "changed" + dir + ",id" + dir
	query += `), chosen AS (
 SELECT id,changed,COUNT(*) OVER() total FROM matched GROUP BY id,changed ORDER BY ` + order + ` LIMIT ? OFFSET ?)
 SELECT id,version,locked,cnt,lead_title,state,pos,aid,COALESCE(article->>'$.title',''),COALESCE(article->>'$.author',''),
 COALESCE(article->>'$.cover_asset_id',''),COALESCE(article->>'$.thumb_media_id',''),url,
 CAST(edited AS SIGNED),favorite,category,tags,IF(?,COALESCE(article->>'$.content',''),''),total
 FROM chosen JOIN matched USING (id,changed) ORDER BY ` + order + ",pos"
	rows, err := tx.QueryContext(ctx, query, append(args, q.Limit, q.Offset, needle != "")...)
	if err != nil {
		return p, err
	}
	defer rows.Close() //nolint:errcheck // Checked below.
	for rows.Next() {
		var g LibraryGroup
		var x LibraryArticle
		var raw []byte
		var body string
		if err = rows.Scan(&g.ID, &g.Revision, &g.Locked, &g.Count, &g.Lead, &g.State, &x.Position, &x.ID, &x.Title, &x.Author, &x.Cover, &x.Thumb, &x.URL, &x.Updated, &x.Favorite, &x.Category, &raw, &body, &p.Total); err != nil {
			return p, err
		}
		if len(raw) > 0 {
			if err = json.Unmarshal(raw, &x.Tags); err != nil {
				return p, err
			}
		}
		x.Snippet = librarySnippet(body, needle)
		if len(p.Items) == 0 || p.Items[len(p.Items)-1].ID != g.ID {
			p.Items = append(p.Items, g)
		}
		n := len(p.Items) - 1
		p.Items[n].Articles = append(p.Items[n].Articles, x)
	}
	return p, rows.Err()
}

type libraryReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readLibraryMeta(ctx context.Context, r libraryReader, scope Scope, id int64) (map[string]libraryMeta, error) {
	var raw []byte
	err := r.QueryRowContext(ctx, "SELECT library_meta FROM official_platform_draft WHERE tenant_id=? AND appid=? AND id=?"+draftBindingFilter, scope.TenantID, scope.AppID, id, provider.Current(ctx).Binding).Scan(&raw)
	if err != nil {
		return nil, err
	}
	m := map[string]libraryMeta{}
	if len(raw) > 0 {
		err = json.Unmarshal(raw, &m)
	}
	return m, err
}
