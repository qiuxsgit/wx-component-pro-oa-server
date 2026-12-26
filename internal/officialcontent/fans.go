package officialcontent

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

type Audience struct {
	Kind     string   `json:"kind"`
	TagID    string   `json:"tag_id,omitempty"`
	Include  []string `json:"include,omitempty"`
	Exclude  []string `json:"exclude,omitempty"`
	MatchAll bool     `json:"match_all,omitempty"`
	OpenIDs  []string `json:"openids,omitempty"`
}

type Fan struct {
	ID       string   `json:"id"`
	OpenID   string   `json:"openid,omitempty"`
	UnionID  string   `json:"unionid,omitempty"`
	Remark   string   `json:"remark,omitempty"`
	WXRemark string   `json:"wx_remark,omitempty"`
	Scene    string   `json:"scene,omitempty"`
	Followed int64    `json:"followed,omitempty"`
	Ended    int64    `json:"ended,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

// Sets contain subscription row IDs. Re-following creates an unrelated ID.
type fanSet map[string]bool
type fanTag struct {
	ID, WXID, Name, WXName string
	Local                  bool
	Members, Actual        fanSet
}

type FanTag struct {
	ID      string `json:"id"`
	WXID    string `json:"wx_id,omitempty"`
	Local   bool   `json:"local"`
	Name    string `json:"name"`
	Count   int    `json:"count"`
	Actual  int    `json:"actual"`
	Pending int    `json:"pending"`
}

func (t fanTag) summary() FanTag {
	out := FanTag{ID: t.ID, WXID: t.WXID, Local: t.Local, Name: t.Name, Count: len(t.Members), Actual: len(t.Actual)}
	if t.WXID != "" {
		if t.WXName != t.Name {
			out.Pending++
		}
		for id := range t.Members {
			if !t.Actual[id] {
				out.Pending++
			}
		}
		for id := range t.Actual {
			if !t.Members[id] {
				out.Pending++
			}
		}
	}
	return out
}

// Only an initial link unions both sides. On later pulls apply remote changes
// everywhere except where there is still a local change awaiting confirmation.
func (t *fanTag) pull(remote fanSet, first bool) {
	next := maps.Clone(remote)
	for id := range t.Members {
		if first || !t.Actual[id] {
			next[id] = true
		}
	}
	if !first {
		for id := range t.Actual {
			if !t.Members[id] {
				delete(next, id)
			}
		}
	}
	t.Members, t.Actual = next, maps.Clone(remote)
}

func resolveFans(a Audience, tags []fanTag, fans []Fan) (string, []string, error) {
	bad := InputError("受众条件已变更，请重新选择")
	if a.Kind != "filter" && (len(a.Include)+len(a.Exclude) > 0 || a.MatchAll) || a.Kind != "tag" && a.TagID != "" || a.Kind != "openids" && len(a.OpenIDs) > 0 {
		return "", nil, bad
	}
	ids := []string{}
	switch a.Kind {
	case "all":
		return "", nil, nil
	case "tag":
		for _, tag := range tags {
			if tag.WXID != "" && tag.WXID == a.TagID && tag.summary().Pending == 0 {
				return tag.WXID, nil, nil
			}
		}
		return "", nil, InputError("微信标签已删除或尚未同步，请核对标签")
	case "openids":
		active := fanSet{}
		for _, f := range fans {
			active[f.OpenID] = true
		}
		for _, id := range a.OpenIDs {
			if active[id] && id != "" {
				ids = append(ids, id)
				delete(active, id)
			}
		}
	case "filter":
		if len(a.Include) == 0 {
			return "", nil, bad
		}
		sets := map[string]fanSet{}
		for _, tag := range tags {
			if tag.summary().Pending == 0 {
				if len(a.Include) == 1 && len(a.Exclude) == 0 && a.Include[0] == tag.ID && tag.WXID != "" {
					return "", nil, bad
				}
				sets[tag.ID] = tag.Members
			}
		}
		for _, id := range slices.Concat(a.Include, a.Exclude) {
			if sets[id] == nil {
				return "", nil, InputError("标签已删除、已变更或尚未同步，请重新选择")
			}
		}
		for _, f := range fans {
			member := func(id string) bool { return sets[id][f.ID] }
			if slices.ContainsFunc(a.Exclude, member) {
				continue
			}
			if a.MatchAll && !slices.ContainsFunc(a.Include, func(id string) bool { return !member(id) }) || !a.MatchAll && slices.ContainsFunc(a.Include, member) {
				ids = append(ids, f.OpenID)
			}
		}
	default:
		return "", nil, bad
	}
	return "", ids, nil
}

const fanWhere = " tenant_id=? AND appid=? AND ownership_binding=? "

func fanArgs(ctx context.Context, scope Scope) []any {
	return []any{scope.TenantID, scope.AppID, provider.Current(ctx).Binding}
}

type fanQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func listFans(ctx context.Context, db fanQuery, scope Scope, lock bool) ([]Fan, error) {
	// Project only trusted values before filtering or deriving a selection.
	o := provider.Current(ctx).OpenAccount
	args := fanArgs(ctx, scope)
	projection := "''"
	switch {
	case o.Legacy():
		projection = "IF(binding_id IS NULL,unionid,'')"
	case o.Bound():
		projection = `IF(f.binding_id=CAST(? AS SIGNED) AND EXISTS (
 SELECT 1 FROM oa_union_identity u WHERE u.binding_id=f.binding_id AND u.openid=f.openid
 AND u.tenant_id=f.tenant_id AND u.appid=f.appid AND u.ownership_binding=f.ownership_binding
 AND u.open_appid=? AND u.unionid=f.unionid AND u.conflict=0),f.unionid,'')`
		args = append([]any{o.BindingID, o.OpenAppID}, args...)
	}
	q := "SELECT id,openid," + projection + ",remark,wx_remark,scene,followed FROM official_fan f WHERE " + fanWhere + " ORDER BY followed DESC,id DESC"
	if lock {
		q += " FOR UPDATE"
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // Read-only query, rows.Err checked below.
	var fans []Fan
	for rows.Next() {
		var f Fan
		if err = rows.Scan(&f.ID, &f.OpenID, &f.UnionID, &f.Remark, &f.WXRemark, &f.Scene, &f.Followed); err != nil {
			return nil, err
		}
		fans = append(fans, f)
	}
	return fans, rows.Err()
}

func fanTags(ctx context.Context, db fanQuery, scope Scope, lock bool) ([]fanTag, error) {
	q := "SELECT payload FROM official_fan_tag WHERE " + fanWhere + " ORDER BY id"
	if lock {
		q += " FOR UPDATE"
	}
	rows, err := db.QueryContext(ctx, q, fanArgs(ctx, scope)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // Read-only query, rows.Err checked below.
	var tags []fanTag
	for rows.Next() {
		var raw []byte
		var t fanTag
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &t); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

func (s *Service) FanTags(ctx context.Context, scope Scope, nativeOnly bool) ([]FanTag, error) {
	tags, err := fanTags(ctx, s.Jobs.db, scope, false)
	items := []FanTag{}
	for _, t := range tags {
		item := t.summary()
		if nativeOnly {
			if item.WXID == "" || item.Pending != 0 {
				continue
			}
			item.Local = false
		}
		items = append(items, item)
	}
	return items, err
}

func (s *Service) ResolveAudience(ctx context.Context, scope Scope, a Audience) (string, []string, error) {
	var fans []Fan
	var tags []fanTag
	var err error
	if a.Kind == "filter" || a.Kind == "tag" {
		tags, err = fanTags(ctx, s.Jobs.db, scope, false)
		if err != nil {
			return "", nil, err
		}
	}
	if a.Kind == "filter" || a.Kind == "openids" {
		fans, err = listFans(ctx, s.Jobs.db, scope, false)
		if err != nil {
			return "", nil, err
		}
	}
	wx, ids, err := resolveFans(a, tags, fans)
	if err == nil && wx != "" {
		token, e := s.fanToken(ctx, scope)
		if e != nil {
			return "", nil, e
		}
		live, e := s.Wx.MenuTags(ctx, token)
		if e != nil {
			return "", nil, e
		}
		for _, t := range live {
			if string(t.ID) == wx {
				return wx, nil, nil
			}
		}
		return "", nil, InputError("微信标签不存在，请同步后重新选择")
	}
	return wx, ids, err
}

func (s *Service) FanEstimate(ctx context.Context, scope Scope, a Audience) (int, error) {
	if a.Kind == "all" {
		if _, _, err := resolveFans(a, nil, nil); err != nil {
			return 0, err
		}
		var n int
		err := s.Jobs.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM official_fan WHERE "+fanWhere, fanArgs(ctx, scope)...).Scan(&n)
		return n, err
	}
	if a.Kind == "tag" {
		tags, err := fanTags(ctx, s.Jobs.db, scope, false)
		if err != nil {
			return 0, err
		}
		wx, _, err := resolveFans(a, tags, nil)
		if err != nil {
			return 0, err
		}
		for _, t := range tags {
			if t.WXID == wx {
				return len(t.Members), nil
			}
		}
	}
	_, ids, err := s.ResolveAudience(ctx, scope, a)
	return len(ids), err
}

type FanFilter struct {
	Status string `json:"status"`
	Word   string `json:"word"`
	Local  string `json:"local"`
	WX     string `json:"wx"`
	Scene  string `json:"scene"`
	From   int64  `json:"from"`
	To     int64  `json:"to"`
	Offset int    `json:"offset"`
	Count  int    `json:"count"`
	All    bool   `json:"all"`
}
type FanPage struct {
	Items     []Fan    `json:"items"`
	OpenIDs   []string `json:"openids,omitempty"`
	Total     int      `json:"total"`
	Active    int      `json:"active"`
	Selected  int      `json:"selected"`
	Added     int      `json:"added"`
	Lost      int      `json:"lost"`
	CanMass   bool     `json:"can_mass"`
	CanRemark bool     `json:"can_remark"`
	Scenes    []string `json:"scenes"`
}

func sortedFanScenes(scenes fanSet) []string {
	out := slices.AppendSeq([]string{}, maps.Keys(scenes))
	slices.Sort(out)
	return out
}

func (s *Service) Fans(ctx context.Context, scope Scope, q FanFilter) (FanPage, error) {
	access := provider.Current(ctx)
	page := FanPage{Items: []Fan{}, CanMass: access.Verified && access.ServiceAccount && slices.Contains(access.FuncIDs, 7), CanRemark: access.Verified && access.ServiceAccount && fanAuthorized(access)}
	db := s.Jobs.db
	fans, err := listFans(ctx, db, scope, false)
	if err != nil {
		return page, err
	}
	tags, err := fanTags(ctx, db, scope, false)
	if err != nil {
		return page, err
	}
	var localMembers, wxMembers fanSet
	for _, t := range tags {
		if t.Local && t.ID == q.Local {
			localMembers = t.Members
		}
		if t.WXID != "" && t.ID == q.WX {
			wxMembers = t.Actual
		}
	}
	page.Active = len(fans)
	if q.Count < 1 || q.Count > 100 {
		q.Count = 10
	}
	word := strings.ToLower(strings.TrimSpace(q.Word))
	scenes := fanSet{}
	add := func(f Fan) {
		if page.Total >= q.Offset && len(page.Items) < q.Count {
			for _, t := range tags {
				if t.Members[f.ID] {
					f.Tags = append(f.Tags, t.ID)
				}
			}
			page.Items = append(page.Items, f)
		}
		page.Total++
	}
	for _, f := range fans {
		if f.Scene != "" {
			scenes[f.Scene] = true
		}
		if q.Status == "off" || q.Scene != "" && q.Scene != f.Scene || f.Followed < q.From || q.To > 0 && f.Followed >= q.To {
			continue
		}
		if word != "" && !strings.Contains(strings.ToLower(strings.Join([]string{f.OpenID, f.UnionID, f.Remark, f.WXRemark}, "\n")), word) {
			continue
		}
		if q.Local != "" && !localMembers[f.ID] || q.WX != "" && !wxMembers[f.ID] {
			continue
		}
		page.Selected++
		if q.All {
			page.OpenIDs = append(page.OpenIDs, f.OpenID)
		}
		add(f)
	}
	page.Scenes = sortedFanScenes(scenes)
	args := fanArgs(ctx, scope)
	page.Added, page.Lost, err = s.fanChanges(ctx, scope)
	if err != nil {
		return page, err
	}
	if (q.Status == "off" || q.Status == "all") && word == "" && q.Local+q.WX+q.Scene == "" && q.From == 0 && q.To == 0 {
		rows, e := db.QueryContext(ctx, "SELECT id,happened FROM official_fan_log WHERE "+fanWhere+" AND kind='unsubscribe' ORDER BY id DESC", args...)
		if e != nil {
			return page, e
		}
		defer rows.Close() //nolint:errcheck // Read-only query, rows.Err checked below.
		for rows.Next() {
			var id, ended int64
			if err = rows.Scan(&id, &ended); err != nil {
				return page, err
			}
			add(Fan{ID: "off" + strconv.FormatInt(id, 10), Ended: ended})
		}
		err = rows.Err()
	}
	return page, err
}

type FanSummary struct {
	Active int `json:"active"`
	Added  int `json:"added_today"`
	Lost   int `json:"lost_today"`
}

// FanSummary aggregates at the database without reading subscriber identities.
func (s *Service) FanSummary(ctx context.Context, scope Scope) (FanSummary, error) {
	var out FanSummary
	active, err := s.FanEstimate(ctx, scope, Audience{Kind: "all"})
	if err != nil {
		return out, err
	}
	out.Active = active
	out.Added, out.Lost, err = s.fanChanges(ctx, scope)
	return out, err
}

func (s *Service) fanChanges(ctx context.Context, scope Scope) (int, int, error) {
	var added, lost int
	start := (time.Now().Unix()+8*3600)/86400*86400 - 8*3600
	args := fanArgs(ctx, scope)
	err := s.Jobs.db.QueryRowContext(ctx, "SELECT COUNT(IF(kind='subscribe',1,NULL)),COUNT(IF(kind='unsubscribe',1,NULL)) FROM official_fan_log WHERE "+fanWhere+" AND happened>=?", append(args, start)...).Scan(&added, &lost)
	return added, lost, err
}
