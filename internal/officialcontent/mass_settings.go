package officialcontent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

type Settings struct {
	ContactsVersion int        `json:"contacts_version"`
	Speed           *int       `json:"speed,omitempty"`
	AllowReprint    *bool      `json:"allow_reprint,omitempty"`
	Contacts        *[]Contact `json:"contacts,omitempty"`
}

type Contact struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

func (s *Service) TrackAccount(ctx context.Context, scope Scope) error {
	if s.Jobs == nil {
		return nil
	}
	var exists bool
	args := fanArgs(ctx, scope)
	if err := s.Jobs.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM official_mass_settings WHERE "+fanWhere+")", args...).Scan(&exists); err != nil || exists {
		return err
	}
	return s.Jobs.ids.Insert(ctx, "official_mass_settings", func(id int64) error {
		_, err := s.Jobs.db.ExecContext(ctx, "INSERT INTO official_mass_settings(tenant_id,appid,ownership_binding,id,contacts) VALUES (?,?,?,?,JSON_ARRAY()) ON DUPLICATE KEY UPDATE appid=appid", append(args, id)...)
		return err
	})
}

func (s *Service) MassSettings(ctx context.Context, scope Scope) (Settings, error) {
	p := provider.Current(ctx).Permissions
	var value Settings
	if !slices.Contains(p, "oa.mass.send") && !slices.Contains(p, "oa.content.manage") {
		return value, provider.ErrForbidden
	}
	var raw []byte
	var allow bool
	err := s.Jobs.db.QueryRowContext(ctx, "SELECT allow_reprint,contacts,contacts_version FROM official_mass_settings WHERE "+fanWhere, fanArgs(ctx, scope)...).Scan(&allow, &raw, &value.ContactsVersion)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return value, err
	}
	value.AllowReprint = &allow
	if slices.Contains(p, "oa.content.manage") {
		contacts := []Contact{}
		if len(raw) > 0 {
			if err = json.Unmarshal(raw, &contacts); err != nil {
				return value, err
			}
		}
		value.Contacts = &contacts
	}
	if slices.Contains(p, "oa.mass.send") {
		value.Speed, _ = officialCall(ctx, s, scope.AppID, true, func(token string) (*int, error) { return s.Wx.MassSpeed(ctx, token, nil) })
	}
	return value, nil
}

func (s *Service) ChangeSettings(ctx context.Context, scope Scope, in Settings) (Settings, error) {
	a := provider.Current(ctx)
	var empty Settings
	if (in.Speed != nil || in.AllowReprint != nil) && !slices.Contains(a.Permissions, "oa.mass.send") || in.Contacts != nil && !slices.Contains(a.Permissions, "oa.content.manage") {
		return empty, provider.ErrForbidden
	}
	if in.Speed != nil && (*in.Speed < 0 || *in.Speed > 4) {
		return empty, InputError("请选择有效的群发速度")
	}
	var contacts any
	if in.Contacts != nil {
		seen := map[string]bool{}
		for i, c := range *in.Contacts {
			c.Value = strings.TrimSpace(c.Value)
			c.Name = strings.TrimSpace(c.Name)
			if c.Name == "" || len(c.Name) > 256 || c.Value == "" || len(c.Value) > 128 || c.Type != "微信号" && c.Type != "OpenID" {
				return empty, InputError("请填写接收人的备注和有效标识")
			}
			if seen[c.Type+c.Value] {
				return empty, InputError("接收人已存在")
			}
			seen[c.Type+c.Value] = true
			(*in.Contacts)[i] = c
		}
		contacts, _ = json.Marshal(*in.Contacts)
	}
	if err := scope.Recheck(ctx); err != nil {
		return empty, err
	}
	if err := s.TrackAccount(ctx, scope); err != nil {
		return empty, err
	}
	if in.Speed != nil {
		if err := ValidateAudienceAccess(ctx, Audience{Kind: "all"}); err != nil {
			return empty, err
		}
		speed, err := officialCall(ctx, s, scope.AppID, true, func(token string) (*int, error) { return s.Wx.MassSpeed(ctx, token, in.Speed) })
		if err != nil {
			return empty, err
		}
		if speed == nil || *speed != *in.Speed {
			return empty, InputError("微信群发速度与设置不一致，请刷新核对")
		}
	}
	if in.Contacts != nil {
		result, err := s.Jobs.db.ExecContext(ctx, "UPDATE official_mass_settings SET contacts=?,contacts_version=contacts_version+1 WHERE "+fanWhere+" AND contacts_version=?", append(append([]any{contacts}, fanArgs(ctx, scope)...), in.ContactsVersion)...)
		if err != nil {
			return empty, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return empty, err
		}
		if n != 1 {
			return empty, InputError("预览名单有更新，请刷新后再修改")
		}
	} else if in.AllowReprint != nil {
		if _, err := s.Jobs.db.ExecContext(ctx, "UPDATE official_mass_settings SET allow_reprint=? WHERE "+fanWhere, append([]any{*in.AllowReprint}, fanArgs(ctx, scope)...)...); err != nil {
			return empty, err
		}
	}
	return s.MassSettings(ctx, scope)
}

// Remove identifiers from contacts and the private pending audience. Bump the job
// version so an already loaded task cannot send a stale recipient list.
func (s *Service) ForgetRecipient(ctx context.Context, scope Scope, openid string) error {
	tx, err := s.Jobs.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // No-op after commit.
	if err = s.forgetRecipient(ctx, tx, scope, openid); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) forgetRecipient(ctx context.Context, tx *sql.Tx, scope Scope, openid string) error {
	if openid == "" {
		return nil
	}
	args := fanArgs(ctx, scope)
	_, err := tx.ExecContext(ctx, `UPDATE official_mass_settings SET contacts_version=contacts_version+1,contacts=JSON_REMOVE(contacts,
 REPLACE(JSON_UNQUOTE(JSON_SEARCH(contacts,'one',?, '!', '$[*].value')),'.value',''))
 WHERE `+fanWhere+` AND JSON_CONTAINS(contacts,JSON_OBJECT('type','OpenID','value',?))`, append(append([]any{strings.NewReplacer("!", "!!", "_", "!_", "%", "!%").Replace(openid)}, args...), openid)...)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE official_publish_job SET payload=JSON_REMOVE(payload,
 JSON_UNQUOTE(JSON_SEARCH(payload,'one',?, '!', '$._task.Audience.openids[*]', '$._task.Sending[*]'))),version=version+1
 WHERE tenant_id=? AND appid=? AND active_draft_hash IS NOT NULL AND payload->>'$._task.Binding'=? AND (JSON_CONTAINS(payload,JSON_QUOTE(?),'$._task.Audience.openids') OR JSON_CONTAINS(payload,JSON_QUOTE(?),'$._task.Sending'))`,
		strings.NewReplacer("!", "!!", "_", "!_", "%", "!%").Replace(openid), scope.TenantID, scope.AppID, provider.Current(ctx).Binding, openid, openid)
	return err
}

type PreviewInput struct {
	MediaID  string `json:"media_id"`
	Revision string `json:"revision"`
	ToUser   string `json:"touser"`
	ToName   string `json:"towxname"`
}

func (s *Service) PreviewDraft(ctx context.Context, scope Scope, in PreviewInput) error {
	if (in.ToUser == "") == (in.ToName == "") || len(in.ToName)+len(in.ToUser) > 128 {
		return InputError("请选择一位预览接收人")
	}
	if err := ValidateAudienceAccess(ctx, Audience{Kind: "all"}); err != nil {
		return err
	}
	d, err := s.GetDraft(ctx, scope.AppID, in.MediaID)
	if err != nil {
		return err
	}
	if d.Revision != in.Revision {
		return ErrRevision
	}
	if err = scope.Recheck(ctx); err != nil {
		return err
	}
	_, err = officialCall(ctx, s, scope.AppID, true, func(token string) (struct{}, error) {
		return struct{}{}, s.Wx.Preview(ctx, token, in.MediaID, in.ToUser, in.ToName)
	})
	return err
}
