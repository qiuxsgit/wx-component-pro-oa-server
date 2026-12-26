package officialcontent

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/callback"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/unionidentity"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func fanAuthorized(a provider.Access) bool {
	return slices.Contains(a.FuncIDs, 2) || slices.Contains(a.FuncIDs, 100)
}
func (s *Service) fanToken(ctx context.Context, scope Scope) (string, error) {
	if !provider.Current(ctx).Verified {
		return "", InputError("请先完成微信认证")
	}
	if !fanAuthorized(provider.Current(ctx)) {
		return "", ErrPermission
	}
	return s.Tokens.Token(ctx, scope.AppID)
}

type FanLog struct {
	Kind     string `json:"kind"`
	Happened int64  `json:"happened"`
	Detail   string `json:"detail"`
}

func (s *Service) FanLogs(ctx context.Context, scope Scope) ([]FanLog, error) {
	rows, err := s.Jobs.db.QueryContext(ctx, "SELECT kind,happened,detail FROM official_fan_log WHERE "+fanWhere+" AND kind IN ('sync','failed','partial','scheduled','running') ORDER BY id DESC LIMIT 100", fanArgs(ctx, scope)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // Read-only query, rows.Err checked below.
	out := []FanLog{}
	for rows.Next() {
		var l FanLog
		if err = rows.Scan(&l.Kind, &l.Happened, &l.Detail); err != nil {
			return nil, err
		}
		if l.Kind == "running" && time.Now().Unix()-l.Happened > 1800 {
			l.Kind, l.Detail = "failed", "同步超时，请重试"
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

type fanExec interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (s *Service) fanLog(ctx context.Context, db fanExec, scope Scope, kind string, at int64, detail string) error {
	id, err := s.Jobs.ids.Next(ctx, "official_fan_log")
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "INSERT INTO official_fan_log (tenant_id,appid,ownership_binding,id,kind,happened,detail) VALUES (?,?,?,?,?,?,?)", append(fanArgs(ctx, scope), id, kind, at, detail)...)
	return err
}

// Serialize tag operations and full pulls across replicas. Events use short
// transactions independently and do not wait for WeChat list pagination.
func (s *Service) fanWrite(ctx context.Context, scope Scope, work func() error) error {
	conn, err := s.Jobs.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close() //nolint:errcheck // Return dedicated lock connection.
	key := "fans:" + revision(fanArgs(ctx, scope))[:48]
	var ok int
	if err = conn.QueryRowContext(ctx, "SELECT GET_LOCK(?,0)", key).Scan(&ok); err != nil {
		return err
	}
	if ok != 1 {
		return InputError("该账号正在同步或更新标签，请稍后重试")
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), "SELECT RELEASE_LOCK(?)", key) //nolint:errcheck // connection-scoped lock
	return work()
}

func saveFanTag(ctx context.Context, tx *sql.Tx, scope Scope, t fanTag) error {
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE official_fan_tag SET wx_id=NULLIF(?,''),payload=? WHERE "+fanWhere+" AND id=?", append(append([]any{t.WXID, data}, fanArgs(ctx, scope)...), t.ID)...)
	return err
}
func (s *Service) newFanTag(ctx context.Context, tx *sql.Tx, scope Scope, t fanTag) (fanTag, error) {
	id, err := s.Jobs.ids.Next(ctx, "official_fan_tag")
	if err != nil {
		return t, err
	}
	t.ID = strconv.FormatInt(id, 10)
	data, err := json.Marshal(t)
	if err != nil {
		return t, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO official_fan_tag (tenant_id,appid,ownership_binding,id,wx_id,payload) VALUES (?,?,?,?,NULLIF(?,''),?)", append(fanArgs(ctx, scope), id, t.WXID, data)...)
	return t, err
}

func (s *Service) pullFans(ctx context.Context, token string, prior []Fan) (map[string]wxopen.FanProfile, error) {
	ids := []string{}
	seen := fanSet{}
	cursor := ""
	total := -1
	for page := 1; ; page++ {
		p, err := s.Wx.FanPage(ctx, token, cursor)
		if err != nil {
			return nil, fanFailure("名单", page, err)
		}
		if total < 0 {
			total = *p.Total
		}
		for _, id := range p.Data.OpenIDs {
			if id == "" || seen[id] {
				return nil, InputError("关注名单重复或不完整，请重试")
			}
			seen[id] = true
			ids = append(ids, id)
		}
		if total != *p.Total || len(ids) > total {
			return nil, InputError("同步期间人数已变化，请重试")
		}
		if len(ids) == total {
			break
		}
		if p.Next == "" || cursor == p.Next || *p.Count == 0 {
			return nil, InputError("关注名单分页不完整，请重试")
		}
		cursor = p.Next
	}
	profiles := map[string]wxopen.FanProfile{}
	batch := 0
	for chunk := range slices.Chunk(ids, 100) {
		batch++
		users, err := s.Wx.FanProfiles(ctx, token, chunk)
		if err != nil {
			return nil, fanFailure("批量资料", batch, err)
		}
		for _, p := range users {
			if !slices.Contains(chunk, p.OpenID) || p.Subscribe == nil || profiles[p.OpenID].Subscribe != nil {
				return nil, fanFailure("批量资料", batch, nil)
			}
			if *p.Subscribe != 1 {
				p, err = s.Wx.FanProfile(ctx, token, p.OpenID)
				if err != nil {
					return nil, fanFailure("单人核对", batch, err)
				}
			}
			if *p.Subscribe == 1 && p.Tags == nil {
				return nil, fanFailure("标签资料", batch, nil)
			}
			profiles[p.OpenID] = p
		}
	}
	for i, f := range prior {
		if seen[f.OpenID] {
			continue
		}
		p, err := s.Wx.FanProfile(ctx, token, f.OpenID)
		if err != nil {
			return nil, fanFailure("失联核对", i+1, err)
		}
		if *p.Subscribe == 1 && p.Tags == nil {
			return nil, fanFailure("失联资料", i+1, nil)
		}
		profiles[f.OpenID] = p
	}
	return profiles, nil
}

func fanFailure(stage string, batch int, err error) error {
	reason := "微信资料缺失或请求失败"
	var api *wxopen.APIError
	if errors.As(err, &api) {
		reason = fmt.Sprintf("微信错误 %d", api.ErrCode)
	}
	return InputError(fmt.Sprintf("%s第 %d 批失败，%s", stage, batch, reason))
}

func (s *Service) StartFanSync(ctx context.Context, scope Scope) error {
	started := make(chan error, 1)
	go func() {
		run, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Minute)
		defer cancel()
		_ = s.runFanSync(run, scope, started)
	}()
	return <-started
}

func (s *Service) SyncFans(ctx context.Context, scope Scope) error {
	return s.runFanSync(ctx, scope, nil)
}

func (s *Service) runFanSync(ctx context.Context, scope Scope, started chan<- error) error {
	err := s.fanWrite(ctx, scope, func() error {
		kind := "scheduled"
		if provider.Current(ctx).UserID != 0 {
			kind = "sync"
		}
		id, err := s.Jobs.ids.Next(ctx, "official_fan_log")
		if err != nil {
			return err
		}
		_, err = s.Jobs.db.ExecContext(ctx, "INSERT INTO official_fan_log (tenant_id,appid,ownership_binding,id,kind,happened,detail) VALUES (?,?,?,?,'running',?,'正在核对关注用户及标签')", append(fanArgs(ctx, scope), id, time.Now().Unix())...)
		if err != nil {
			return err
		}
		if started != nil {
			started <- nil
			started = nil
		}
		detail, err := s.syncFans(ctx, scope)
		if err != nil {
			kind, detail = "failed", "同步失败，请检查授权及网络后重试"
			var input InputError
			if errors.As(err, &input) || errors.Is(err, ErrPermission) {
				detail = err.Error()
			}
		} else if detail != "" {
			kind = "partial"
		} else {
			detail = "已核对关注用户及标签"
		}
		_, logErr := s.Jobs.db.ExecContext(context.WithoutCancel(ctx), "UPDATE official_fan_log SET kind=?,happened=?,detail=? WHERE id=?", kind, time.Now().Unix(), detail, id)
		if err != nil {
			return err
		}
		return logErr
	})
	if started != nil {
		started <- err
	}
	return err
}

func (s *Service) syncFans(ctx context.Context, scope Scope) (string, error) {
	token, err := s.fanToken(ctx, scope)
	if err != nil {
		return "", err
	}
	db := s.Jobs.db
	args := fanArgs(ctx, scope)
	// Both known and unknown unsubscriptions invalidate the anonymous snapshot.
	// A person who joined and left mid-pull is absent from both local lists.
	const checkpoint = "SELECT COALESCE(MAX(id),0) FROM official_fan_log WHERE " + fanWhere + " AND kind IN ('interrupted','unsubscribe')"
	var before, after int64
	if err = db.QueryRowContext(ctx, checkpoint, args...).Scan(&before); err != nil {
		return "", err
	}
	prior, err := listFans(ctx, db, scope, false)
	if err != nil {
		return "", err
	}
	profiles, err := s.pullFans(ctx, token, prior)
	if err != nil {
		return "", err
	}
	online, err := s.Wx.MenuTags(ctx, token)
	if err != nil {
		return "", fanFailure("标签", 1, err)
	}
	if scope.Recheck != nil {
		if err = scope.Recheck(ctx); err != nil {
			return "", err
		}
	}
	if err = recheckFanAccount(ctx, scope); err != nil {
		return "", err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback() //nolint:errcheck // No-op after commit.
	tags, err := fanTags(ctx, tx, scope, true)
	if err != nil {
		return "", err
	}
	current, err := listFans(ctx, tx, scope, true)
	if err != nil {
		return "", err
	}
	if err = tx.QueryRowContext(ctx, checkpoint, args...).Scan(&after); err != nil {
		return "", err
	}
	if before != after {
		return "", InputError("同步期间收到取关事件，请重试")
	}
	old, active := map[string]Fan{}, map[string]Fan{}
	for _, f := range prior {
		old[f.OpenID] = f
	}
	for _, f := range current {
		active[f.OpenID] = f
	}
	members := map[string]fanSet{}
	for _, t := range online {
		members[string(t.ID)] = fanSet{}
	}
	inserts := []Fan{}
	conflicts := 0
	for oid, p := range profiles {
		if *p.Subscribe == 1 {
			conflict, e := s.collectFan(ctx, tx, scope, oid, p.UnionID)
			if e != nil {
				return "", e
			}
			if conflict {
				conflicts++
				p.UnionID = ""
			}
		}
		f := active[oid]
		if old[oid].ID != f.ID {
			continue
		}
		// An old pull must not roll back a newer subscription or its confirmed tags.
		if *p.Subscribe == 1 && f.Followed > p.Followed {
			for _, tag := range tags {
				if set := members[tag.WXID]; set != nil && tag.Actual[f.ID] {
					set[f.ID] = true
				}
			}
			continue
		}
		if f.ID != "" && (*p.Subscribe == 0 || p.Followed > f.Followed) {
			if err = s.removeFan(ctx, tx, scope, f, 0); err != nil {
				return "", err
			}
			for _, tag := range tags {
				delete(tag.Members, f.ID)
				delete(tag.Actual, f.ID)
			}
			f = Fan{}
		}
		if *p.Subscribe == 0 {
			continue
		}
		newFan := f.ID == ""
		if newFan {
			id, e := s.Jobs.ids.Next(ctx, "official_fan")
			if e != nil {
				return "", e
			}
			f = Fan{ID: strconv.FormatInt(id, 10), OpenID: oid}
		}
		if provider.Current(ctx).OpenAccount.Bound() && p.UnionID == "" {
			p.UnionID = f.UnionID
		}
		if f.UnionID != p.UnionID || f.Scene != p.Scene || f.Followed != p.Followed || f.WXRemark != p.Remark || newFan {
			f.UnionID, f.Scene, f.Followed, f.WXRemark = p.UnionID, p.Scene, p.Followed, p.Remark
			inserts = append(inserts, f)
		}
		for _, id := range p.Tags {
			if set := members[string(id)]; set != nil {
				set[f.ID] = true
			}
		}
	}
	if err = saveFanProfiles(ctx, tx, scope, inserts); err != nil {
		return "", err
	}
	names := map[string]string{}
	for _, t := range online {
		names[string(t.ID)] = t.Name
	}
	pending := 0
	for _, t := range tags {
		if t.WXID != "" {
			name, exists := names[t.WXID]
			if !exists {
				// Only detach a missing tag after a second successful read.
				confirm, e := s.Wx.MenuTags(ctx, token)
				if e != nil {
					return "", fanFailure("标签删除核对", 1, e)
				}
				for _, w := range confirm {
					if string(w.ID) == t.WXID {
						return "", InputError("微信标签已变化，请重试")
					}
				}
				if !t.Local {
					if err = deleteFanTag(ctx, tx, scope, t.ID); err != nil {
						return "", err
					}
					continue
				}
				t.WXID, t.WXName, t.Actual = "", "", fanSet{}
			} else {
				if t.Name == t.WXName {
					t.Name = name
				}
				t.WXName = name
				t.pull(members[t.WXID], false)
				delete(names, t.WXID)
				pending += t.summary().Pending
			}
		}
		if err = saveFanTag(ctx, tx, scope, t); err != nil {
			return "", err
		}
	}
	for id, name := range names {
		t := fanTag{Name: name, WXName: name, WXID: id, Members: members[id], Actual: members[id]}
		if _, err = s.newFanTag(ctx, tx, scope, t); err != nil {
			return "", err
		}
	}
	detail := ""
	if pending != 0 {
		detail = fmt.Sprintf("标签仍有 %d 项差异，请在标签管理中核对", pending)
	}
	if conflicts > 0 {
		detail = strings.TrimSpace(fmt.Sprintf("%s 有 %d 项微信身份冲突，请核实", detail, conflicts))
	}
	return detail, tx.Commit()
}

func recheckFanAccount(ctx context.Context, scope Scope) error {
	a := provider.Current(ctx)
	if a.Client == nil {
		if a.OpenAccount == nil {
			return nil
		}
		return provider.ErrUnavailable
	}
	current, err := a.Client.AccountAccess(ctx, scope.TenantID, scope.AppID, a.Binding)
	if err != nil {
		return err
	}
	if !a.OpenAccount.Same(current.OpenAccount) {
		return InputError("开放平台绑定已变化，请重试")
	}
	if !current.Verified || !fanAuthorized(current) {
		return ErrPermission
	}
	return nil
}

func (s *Service) collectFan(ctx context.Context, tx *sql.Tx, scope Scope, openID, unionID string) (bool, error) {
	a := provider.Current(ctx)
	o := a.OpenAccount
	if !o.Bound() || unionID == "" {
		return false, nil
	}
	return s.Unions.Save(ctx, tx, unionidentity.Row{
		Scope:  unionidentity.Scope{TenantID: scope.TenantID, AppID: scope.AppID, Ownership: a.Binding, BindingID: o.BindingID, OpenAppID: o.OpenAppID},
		OpenID: openID, UnionID: unionID, Source: "fan",
	})
}

func saveFanProfiles(ctx context.Context, tx *sql.Tx, scope Scope, updates []Fan) error {
	o := provider.Current(ctx).OpenAccount
	var version any
	if o.Bound() {
		version = o.BindingID
	}
	for batch := range slices.Chunk(updates, 300) {
		var args []any
		for _, f := range batch {
			args = append(args, fanArgs(ctx, scope)...)
			if !o.Legacy() && !o.Bound() {
				f.UnionID = ""
			}
			args = append(args, f.ID, f.OpenID, f.UnionID, version, f.Remark, f.WXRemark, f.Scene, f.Followed)
		}
		values := strings.TrimSuffix(strings.Repeat("(?,?,?,?,?,?,?,?,?,?,?),", len(batch)), ",")
		_, err := tx.ExecContext(ctx, "INSERT INTO official_fan (tenant_id,appid,ownership_binding,id,openid,unionid,binding_id,remark,wx_remark,scene,followed) VALUES "+values+" ON DUPLICATE KEY UPDATE unionid=VALUES(unionid),binding_id=VALUES(binding_id),wx_remark=VALUES(wx_remark),scene=VALUES(scene),followed=VALUES(followed)", args...)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) removeFan(ctx context.Context, tx *sql.Tx, scope Scope, f Fan, at int64) error {
	if err := s.forgetRecipient(ctx, tx, scope, f.OpenID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM official_fan WHERE "+fanWhere+" AND id=?", append(fanArgs(ctx, scope), f.ID)...); err != nil {
		return err
	}
	return s.fanLog(ctx, tx, scope, "unsubscribe", at, "")
}

func (s *Service) HandleFanEvent(ctx context.Context, scope Scope, msg *callback.Message) error {
	oid := msg.FromUserName
	event := strings.ToLower(msg.Event)
	if oid == "" || (event != "subscribe" && event != "unsubscribe") {
		return nil
	}
	var envelope struct{ CreateTime int64 }
	_ = xml.Unmarshal(msg.Raw, &envelope)
	at := envelope.CreateTime
	var unionID string
	tx, err := s.Jobs.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // No-op after commit.
	tags, err := fanTags(ctx, tx, scope, true)
	if err != nil {
		return err
	}
	f := Fan{OpenID: oid}
	err = tx.QueryRowContext(ctx, "SELECT id,followed FROM official_fan WHERE "+fanWhere+" AND openid=? FOR UPDATE", append(fanArgs(ctx, scope), oid)...).Scan(&f.ID, &f.Followed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if event == "unsubscribe" && at > 0 && at < f.Followed {
		return nil
	}
	if event == "subscribe" {
		if f.ID != "" && at <= f.Followed {
			return nil
		}
		// Never recreate a profile from replayed historical subscription data.
		// The watermark is anonymous. Ask WeChat if this might be an old
		// event, without retaining an OpenID tombstone for each unsubscribe.
		var last int64
		if err = tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(happened),0) FROM official_fan_log WHERE "+fanWhere+" AND kind IN ('unsubscribe','interrupted')", fanArgs(ctx, scope)...).Scan(&last); err != nil {
			return err
		}
		if at <= last || time.Now().Unix()-at > 300 {
			token, e := s.fanToken(ctx, scope)
			if e != nil {
				return e
			}
			p, e := s.Wx.FanProfile(ctx, token, oid)
			if e != nil || *p.Subscribe == 0 {
				return e
			}
			if e = recheckFanAccount(ctx, scope); e != nil {
				return e
			}
			conflict, e := s.collectFan(ctx, tx, scope, oid, p.UnionID)
			if e != nil {
				return e
			}
			if conflict {
				if e = s.fanLog(ctx, tx, scope, "partial", time.Now().Unix(), "微信身份冲突，请核实"); e != nil {
					return e
				}
			} else {
				unionID = p.UnionID
			}
			at = p.Followed
			if f.ID != "" && at <= f.Followed {
				return tx.Commit()
			}
		}
	}
	if f.ID != "" {
		ended := at
		if event == "subscribe" {
			ended = 0 // No timestamp is known for the missed unsubscribe.
		}
		if err = s.removeFan(ctx, tx, scope, f, ended); err != nil {
			return err
		}
		for _, t := range tags {
			if !t.Members[f.ID] && !t.Actual[f.ID] {
				continue
			}
			delete(t.Members, f.ID)
			delete(t.Actual, f.ID)
			if err = saveFanTag(ctx, tx, scope, t); err != nil {
				return err
			}
		}
	} else if event == "unsubscribe" {
		if err = s.forgetRecipient(ctx, tx, scope, oid); err != nil {
			return err
		}
		if err = s.fanLog(ctx, tx, scope, "interrupted", at, ""); err != nil {
			return err
		}
	}
	if event == "subscribe" {
		id, e := s.Jobs.ids.Next(ctx, "official_fan")
		if e != nil {
			return e
		}
		fresh := Fan{ID: strconv.FormatInt(id, 10), OpenID: oid, UnionID: unionID, Followed: at}
		if strings.HasPrefix(msg.EventKey, "qrscene_") {
			fresh.Scene = "ADD_SCENE_QR_CODE"
		}
		if err = saveFanProfiles(ctx, tx, scope, []Fan{fresh}); err != nil {
			return err
		}
		if at == envelope.CreateTime {
			if err = s.fanLog(ctx, tx, scope, event, at, ""); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
