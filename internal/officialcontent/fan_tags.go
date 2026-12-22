package officialcontent

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

type FanChange struct {
	Action   string   `json:"action"`
	ID       string   `json:"id"`
	Side     string   `json:"side"`
	Name     string   `json:"name"`
	Target   string   `json:"target"`
	Revision string   `json:"revision"`
	OpenIDs  []string `json:"openids"`
	Tags     []string `json:"tags"`
	Remark   string   `json:"remark"`
	WXRemark string   `json:"wx_remark"`
}
type FanMerge struct {
	Local    int    `json:"local"`
	WX       int    `json:"wx"`
	Overlap  int    `json:"overlap"`
	Total    int    `json:"total"`
	Revision string `json:"revision"`
}

func deleteFanTag(ctx context.Context, tx *sql.Tx, scope Scope, id string) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM official_fan_tag WHERE "+fanWhere+" AND id=?", append(fanArgs(ctx, scope), id)...)
	return err
}

func (s *Service) ChangeFans(ctx context.Context, scope Scope, in FanChange) (FanMerge, error) {
	var preview FanMerge
	err := s.fanWrite(ctx, scope, func() error {
		if scope.Recheck != nil {
			if err := scope.Recheck(ctx); err != nil {
				return err
			}
		}
		tx, err := s.Jobs.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback() //nolint:errcheck // No-op after commit.
		tags, err := fanTags(ctx, tx, scope, true)
		if err != nil {
			return err
		}
		dirty := []fanTag{}
		if in.Action == "add" || in.Action == "remove" || in.Action == "edit" {
			dirty, err = s.editFans(ctx, tx, scope, in, tags)
		} else {
			var tag fanTag
			tag, preview, err = s.editTag(ctx, tx, scope, in, tags)
			if tag.ID != "" {
				dirty = append(dirty, tag)
			}
		}
		if err != nil || in.Action == "preview" {
			return err
		}
		var pending []string
		for _, t := range dirty {
			if err = saveFanTag(ctx, tx, scope, t); err != nil {
				return err
			}
			if t.summary().Pending > 0 {
				pending = append(pending, t.ID)
			}
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		if len(pending) == 0 {
			return nil
		}
		// Persist the requested membership before writing to WeChat.
		return s.pushFanTags(ctx, scope, pending)
	})
	return preview, err
}

func (s *Service) editFans(ctx context.Context, tx *sql.Tx, scope Scope, in FanChange, tags []fanTag) ([]fanTag, error) {
	if len(in.OpenIDs) == 0 || in.Action == "edit" && len(in.OpenIDs) != 1 || in.Action != "edit" && len(in.Tags) == 0 {
		return nil, InputError("请选择粉丝和标签")
	}
	fans, err := listFans(ctx, tx, scope, false)
	if err != nil {
		return nil, err
	}
	byID := map[string]Fan{}
	for _, f := range fans {
		byID[f.OpenID] = f
	}
	chosen := fanSet{}
	for _, id := range in.OpenIDs {
		if byID[id].ID == "" {
			return nil, InputError("名单中有已取关或无效粉丝，请重新选择")
		}
		chosen[byID[id].ID] = true
	}
	for _, id := range in.Tags {
		if !slices.ContainsFunc(tags, func(t fanTag) bool { return t.ID == id }) {
			return nil, ErrNotFound
		}
	}
	dirty := []fanTag{}
	for _, t := range tags {
		selected := slices.Contains(in.Tags, t.ID)
		if in.Action != "edit" && !selected {
			continue
		}
		add := selected && in.Action != "remove"
		changed := false
		for id := range chosen {
			if t.Members[id] == add {
				continue
			}
			changed = true
			if add {
				t.Members[id] = true
			} else {
				delete(t.Members, id)
			}
		}
		if changed {
			dirty = append(dirty, t)
		}
	}
	if in.Action == "edit" {
		f := byID[in.OpenIDs[0]]
		if len([]rune(in.Remark)) > 128 {
			return nil, InputError("本地备注不能超过 128 字")
		}
		if in.WXRemark != f.WXRemark {
			a := provider.Current(ctx)
			if !a.Verified || !a.ServiceAccount {
				return nil, InputError("仅认证服务号支持设置微信备注")
			}
			if len(in.WXRemark) >= 30 {
				return nil, InputError("微信备注须少于 30 字节")
			}
			token, e := s.fanToken(ctx, scope)
			if e != nil {
				return nil, e
			}
			if e = s.Wx.FanRemark(ctx, token, f.OpenID, in.WXRemark); e != nil {
				return nil, e
			}
		}
		_, err = tx.ExecContext(ctx, "UPDATE official_fan SET remark=?,wx_remark=? WHERE "+fanWhere+" AND id=?", append(append([]any{in.Remark, in.WXRemark}, fanArgs(ctx, scope)...), f.ID)...)
	}
	return dirty, err
}

func (s *Service) editTag(ctx context.Context, tx *sql.Tx, scope Scope, in FanChange, tags []fanTag) (fanTag, FanMerge, error) {
	var t, other fanTag
	var merge FanMerge
	var empty fanTag
	for _, item := range tags {
		if item.ID == in.ID {
			t = item
		}
		if item.ID == in.Target {
			other = item
		}
	}
	if in.Side != "local" && in.Side != "wx" {
		return empty, merge, InputError("请选择标签类型")
	}
	local := in.Side == "local"
	if in.Action != "create" && (t.ID == "" || local && !t.Local || !local && t.WXID == "") {
		return empty, merge, ErrNotFound
	}
	name := strings.TrimSpace(in.Name)
	if (in.Action == "create" || in.Action == "rename") && (name == "" || len([]rune(name)) > 64) {
		return empty, merge, InputError("标签名称须为 1 至 64 字")
	}
	switch in.Action {
	case "create":
		t = fanTag{Name: name, Local: local, Members: fanSet{}, Actual: fanSet{}}
		if !local {
			token, err := s.fanToken(ctx, scope)
			if err != nil {
				return empty, merge, err
			}
			t.WXID, err = s.Wx.CreateFanTag(ctx, token, name)
			if err != nil {
				return empty, merge, err
			}
			t.WXName = name
		}
		_, err := s.newFanTag(ctx, tx, scope, t)
		return empty, merge, err
	case "rename":
		t.Name = name
	case "preview", "link":
		if t.Local && t.WXID != "" || t.summary().Pending > 0 {
			return empty, merge, InputError("标签已关联或有待同步变更")
		}
		if in.Target == "" {
			other = fanTag{Name: t.Name, Local: !local, Members: fanSet{}, Actual: fanSet{}}
		} else if other.ID == "" || other.Local == local || other.Local && other.WXID != "" || other.summary().Pending > 0 {
			return empty, merge, InputError("对端标签不可关联")
		}
		if !local {
			t, other = other, t
		}
		merge = FanMerge{Local: len(t.Members), WX: len(other.Members), Revision: revision([]fanTag{t, other})}
		for id := range t.Members {
			if other.Members[id] {
				merge.Overlap++
			}
		}
		merge.Total = merge.Local + merge.WX - merge.Overlap
		if in.Action == "preview" {
			return empty, merge, nil
		}
		if in.Revision != merge.Revision {
			return empty, merge, InputError("标签成员已变更，请重新核对")
		}
		if other.ID == "" {
			token, err := s.fanToken(ctx, scope)
			if err != nil {
				return empty, merge, err
			}
			other.WXID, err = s.Wx.CreateFanTag(ctx, token, t.Name)
			if err != nil {
				return empty, merge, err
			}
		} else if t.ID == "" {
			t.ID = other.ID
		} else if err := deleteFanTag(ctx, tx, scope, other.ID); err != nil {
			return empty, merge, err
		}
		t.WXID, t.Name, t.WXName = other.WXID, other.Name, other.Name
		t.pull(other.Members, true)
	case "unlink", "delete":
		if in.Action == "unlink" && (!t.Local || t.WXID == "") {
			return empty, merge, InputError("标签未关联")
		}
		if in.Action == "delete" && !local {
			token, err := s.fanToken(ctx, scope)
			if err != nil {
				return empty, merge, err
			}
			if err = s.Wx.ChangeFanTag(ctx, token, t.WXID, ""); err != nil {
				return empty, merge, err
			}
		}
		if !t.Local || t.WXID == "" {
			return empty, merge, deleteFanTag(ctx, tx, scope, t.ID)
		}
		wx := fanTag{ID: t.ID, WXID: t.WXID, Name: t.WXName, WXName: t.WXName, Members: maps.Clone(t.Actual), Actual: t.Actual}
		if in.Action == "delete" && local {
			return wx, merge, nil
		}
		t.WXID, t.WXName, t.Actual = "", "", fanSet{}
		if in.Action == "unlink" {
			if err := saveFanTag(ctx, tx, scope, t); err != nil {
				return empty, merge, err
			}
			_, err := s.newFanTag(ctx, tx, scope, wx)
			return empty, merge, err
		}
	case "discard", "retry":
		if t.WXID == "" {
			return empty, merge, ErrNotFound
		}
		if err := s.recheckFanTag(ctx, tx, scope, &t); err != nil {
			return empty, merge, err
		}
		if in.Action == "discard" {
			t.Name, t.Members = t.WXName, maps.Clone(t.Actual)
		}
	default:
		return empty, merge, InputError("未知标签操作")
	}
	return t, merge, nil
}

func (s *Service) pushFanTags(ctx context.Context, scope Scope, pending []string) error {
	token, err := s.fanToken(ctx, scope)
	if err != nil {
		return err
	}
	fans, err := listFans(ctx, s.Jobs.db, scope, false)
	if err != nil {
		return err
	}
	tags, err := fanTags(ctx, s.Jobs.db, scope, false)
	if err != nil {
		return err
	}
	byID := map[string]string{}
	for _, f := range fans {
		byID[f.OpenID] = f.ID
	}
	totals := map[string]int{}
	for _, t := range tags {
		for id := range t.Actual {
			totals[id]++
		}
	}
	var reason error
	for _, add := range []bool{false, true} {
		for i := range tags {
			t := &tags[i]
			if !slices.Contains(pending, t.ID) {
				continue
			}
			if !add && t.WXName != t.Name {
				if err = s.Wx.ChangeFanTag(ctx, token, t.WXID, t.Name); err != nil {
					reason = fanFailure("重命名", 1, err)
				} else {
					t.WXName = t.Name
				}
			}
			var ids []string
			for _, f := range fans {
				if t.Members[f.ID] != add || t.Actual[f.ID] == add {
					continue
				}
				if add && totals[f.ID] >= 20 {
					reason = InputError("部分粉丝已达到 20 个微信标签上限")
					continue
				}
				ids = append(ids, f.OpenID)
			}
			n := 0
			for batch := range slices.Chunk(ids, 50) {
				n++
				if scope.Recheck != nil {
					if err = scope.Recheck(ctx); err != nil {
						return err
					}
				}
				if e := s.Wx.TagFans(ctx, token, t.WXID, batch, add); e != nil {
					reason = fanFailure("标签变更", n, e)
				}
				// Re-read the affected users even on failure: a batch may have partly succeeded.
				if e := s.checkTagBatch(ctx, token, t, batch, byID, totals); e != nil {
					reason = fanFailure("标签核对", n, e)
				}
			}
		}
	}
	tx, err := s.Jobs.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // No-op after commit.
	current, err := fanTags(ctx, tx, scope, true)
	if err != nil {
		return err
	}
	left := 0
	for _, t := range current {
		if !slices.Contains(pending, t.ID) {
			continue
		}
		for _, updated := range tags {
			if t.ID != updated.ID {
				continue
			}
			t.WXName = updated.WXName
			// An intervening unsubscribe removes both sets. Never put those IDs back.
			for id := range updated.Actual {
				if t.Members[id] {
					t.Actual[id] = true
				}
			}
			for id := range t.Actual {
				if !updated.Actual[id] {
					delete(t.Actual, id)
				}
			}
			if err = saveFanTag(ctx, tx, scope, t); err != nil {
				return err
			}
			left += t.summary().Pending
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if left == 0 {
		return nil
	}
	detail := fmt.Sprintf("仍有 %d 项差异，请在标签管理中核对", left)
	if reason != nil {
		detail = reason.Error() + "，" + detail
	}
	if err = s.fanLog(ctx, s.Jobs.db, scope, "partial", time.Now().Unix(), detail); err != nil {
		return err
	}
	return InputError(detail)
}

func (s *Service) checkTagBatch(ctx context.Context, token string, t *fanTag, batch []string, byID map[string]string, totals map[string]int) error {
	users, err := s.Wx.FanProfiles(ctx, token, batch)
	if err != nil {
		return err
	}
	seen := fanSet{}
	for _, p := range users {
		if p.Subscribe == nil || *p.Subscribe != 1 || p.Tags == nil || !slices.Contains(batch, p.OpenID) || seen[p.OpenID] {
			return InputError("微信标签资料不完整，请先同步粉丝")
		}
		seen[p.OpenID] = true
		id := byID[p.OpenID]
		if totals != nil {
			totals[id] = len(p.Tags)
		}
		if slices.Contains(p.Tags, wxopen.OfficialID(t.WXID)) {
			t.Actual[id] = true
		} else {
			delete(t.Actual, id)
		}
	}
	return nil
}

// A failed batch can have been applied remotely. Verify before retry or discard.
func (s *Service) recheckFanTag(ctx context.Context, tx *sql.Tx, scope Scope, t *fanTag) error {
	token, err := s.fanToken(ctx, scope)
	if err != nil {
		return err
	}
	live, err := s.Wx.MenuTags(ctx, token)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(live, func(tag wxopen.MenuTag) bool { return string(tag.ID) == t.WXID })
	if idx < 0 {
		return InputError("微信标签已变化，请先同步粉丝")
	}
	if t.Name == t.WXName {
		t.Name = live[idx].Name
	}
	t.WXName = live[idx].Name
	fans, err := listFans(ctx, tx, scope, false)
	if err != nil {
		return err
	}
	var ids []string
	byID := map[string]string{}
	for _, f := range fans {
		if t.Members[f.ID] != t.Actual[f.ID] {
			ids = append(ids, f.OpenID)
			byID[f.OpenID] = f.ID
		}
	}
	for batch := range slices.Chunk(ids, 100) {
		if err = s.checkTagBatch(ctx, token, t, batch, byID, nil); err != nil {
			return err
		}
	}
	return nil
}
