package officialcontent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func (s *Service) DraftStatus(ctx context.Context, scope Scope, d *Draft) error {
	id, current, err := s.PlatformDraftLink(ctx, scope, d.MediaID)
	if err != nil {
		return err
	}
	d.PlatformDraftID, d.PlatformCurrent = id, current
	if current {
		p, err := s.Jobs.platformDraft(ctx, scope, id)
		if err != nil {
			return err
		}
		d.PlatformRevision, d.PlatformChanged = p.Revision, p.Revision != p.PushedRevision
		d.PushMatched = p.WechatMediaID == d.MediaID && p.wechatRevision != "" &&
			p.wechatRevision == revision(wechatDraftFingerprints(d.Articles))
	}
	d.ActiveJobID, err = s.ActiveJob(ctx, scope, d.MediaID)
	return err
}

func (s *Service) ActiveJob(ctx context.Context, scope Scope, media string) (int64, error) {
	if s.Jobs == nil {
		return 0, nil
	}
	job, err := s.Jobs.active(ctx, scope.AppID, media)
	if errors.Is(err, ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !job.visible(ctx, scope) {
		return 0, ErrDraftBusy
	}
	return job.ID, nil
}

func (j *PublishJob) visible(ctx context.Context, scope Scope) bool {
	return j.tenantID == scope.TenantID && j.appID == scope.AppID && (j.private.Binding == "" || j.private.Binding == provider.Current(ctx).Binding)
}

func ValidateAudienceAccess(ctx context.Context, a Audience) error {
	access := provider.Current(ctx)
	if !access.Verified || !slices.Contains(access.FuncIDs, 7) {
		return ErrPermission
	}
	if a.list() {
		if !access.ServiceAccount {
			return InputError("只有认证服务号支持指定粉丝群发")
		}
		if !slices.Contains(access.Permissions, "oa.fans.view") {
			return provider.ErrForbidden
		}
	}
	return nil
}

func (s *Service) AudienceEstimate(ctx context.Context, scope Scope, a Audience) (int, int, error) {
	if err := ValidateAudienceAccess(ctx, a); err != nil {
		return 0, 0, err
	}
	n, err := s.FanEstimate(ctx, scope, a)
	batches := 1
	if a.list() {
		batches = len(splitMass(n))
	}
	return n, batches, err
}

func (s *Service) audienceLabel(ctx context.Context, scope Scope, a Audience) (string, error) {
	if a.Kind == "all" {
		return "全部粉丝", nil
	}
	if a.Kind == "openids" {
		return "指定粉丝", nil
	}
	tags, err := s.FanTags(ctx, scope, false)
	if err != nil {
		return "", err
	}
	names := map[string]string{}
	for _, t := range tags {
		if a.Kind == "tag" && t.WXID == a.TagID {
			return t.Name, nil
		}
		names[t.ID] = t.Name
	}
	if a.Kind != "filter" {
		return "", InputError("请重新选择群发标签")
	}
	title := "任一标签："
	if a.MatchAll {
		title = "全部标签："
	}
	for i, id := range a.Include {
		if i > 0 {
			title += "、"
		}
		title += names[id]
	}
	if len(a.Exclude) > 0 {
		out := []string{}
		for _, id := range a.Exclude {
			out = append(out, names[id])
		}
		title += "，排除：" + strings.Join(out, "、")
	}
	return title, nil
}

const invalidSchedule = InputError("请选择未来一个月内的五分钟整档，秒数必须为零")

func validSchedule(now, when time.Time) bool {
	if !when.After(now) || !when.Equal(when.Truncate(5*time.Minute)) {
		return false
	}
	now = now.In(time.FixedZone("CST", 8*3600))
	year, month, day := now.Date()
	lastDay := time.Date(year, month+2, 0, 0, 0, 0, 0, now.Location()).Day()
	limit := now.AddDate(0, 1, min(day, lastDay)-day)
	return !when.After(limit)
}

func (s *Service) StartPublication(ctx context.Context, scope Scope, in PublishInput) (PublishJob, error) {
	var j PublishJob
	if in.Mode == "" {
		in.Mode = "publish"
	}
	j.Mode = in.Mode
	if in.Mode == "mass" {
		j.private.Audience = in.Audience
	}
	if !j.permits(ctx) {
		return j, provider.ErrForbidden
	}
	if in.Mode != "mass" && in.Mode != "publish" || in.MediaID == "" || in.Revision == "" {
		return j, InputError("请从微信草稿选择图文和发布方式")
	}
	now := time.Now().UTC()
	j.private.NextAt = &now
	if in.ScheduledAt != nil {
		when := in.ScheduledAt.UTC()
		if !validSchedule(now, when) {
			return j, invalidSchedule
		}
		j.ScheduledAt = &when
		j.private.NextAt = &when
	}
	access := provider.Current(ctx)
	if j.Mode == "publish" && (!access.Verified || !slices.Contains(access.FuncIDs, 7)) {
		return j, ErrPermission
	}
	if j.Mode == "mass" {
		n, batches, err := s.AudienceEstimate(ctx, scope, in.Audience)
		if err != nil {
			return j, err
		}
		if batches == 0 {
			return j, InputError("指定群发至少需要 2 名有效粉丝")
		}
		j.Planned = n
		j.AudienceLabel, err = s.audienceLabel(ctx, scope, in.Audience)
		if err != nil {
			return j, err
		}
		j.AllowReprint = in.AllowReprint
		if in.Audience.Kind == "openids" {
			_, j.private.Audience.OpenIDs, err = s.ResolveAudience(ctx, scope, in.Audience)
			if err != nil {
				return j, err
			}
		}
	}
	if _, err := s.token(ctx, scope.AppID, true); err != nil {
		return j, err
	}
	unlock, err := s.lockDraft(ctx, scope.AppID, in.MediaID)
	if err != nil && !errors.Is(err, ErrDraftBusy) {
		return j, err
	}
	if err == nil {
		defer unlock()
	}
	active, findErr := s.Jobs.active(ctx, scope.AppID, in.MediaID)
	if findErr == nil {
		if active.visible(ctx, scope) && j.Mode == "publish" && active.Mode == "publish" && active.revision == in.Revision {
			return s.ageJob(ctx, active)
		}
		return j, ErrDraftBusy
	}
	if !errors.Is(findErr, ErrNotFound) {
		return j, findErr
	}
	if err != nil {
		return j, err
	}
	if past, e := s.Jobs.succeeded(ctx, scope, in.Revision); e == nil && past.MediaID == in.MediaID {
		if j.Mode == "publish" && past.Mode == "publish" && past.visible(ctx, scope) {
			return past, nil
		}
		return j, ErrDraftBusy
	} else if e != nil && !errors.Is(e, ErrNotFound) {
		return j, e
	}
	d, err := s.GetDraft(ctx, scope.AppID, in.MediaID)
	if err != nil {
		if in.Mode == "publish" && isMissingWechatDraft(err) {
			if id, current, e := s.PlatformDraftLink(ctx, scope, in.MediaID); e == nil && current {
				p, e := s.GetPlatformDraft(ctx, scope, id)
				if e == nil && p.Revision == p.PushedRevision && validateLink(p, in.MediaID, "") == nil {
					return s.startMissingPlatformPublishReview(ctx, scope, p)
				}
			}
		}
		return j, err
	}
	if d.Revision != in.Revision {
		return j, ErrRevision
	}
	id, current, err := s.PlatformDraftLink(ctx, scope, d.MediaID)
	if err != nil {
		return j, err
	}
	if id != 0 {
		if !current {
			return j, ErrManagedDraft
		}
		release, err := s.lockDraft(ctx, scope.AppID, localDraftLockKey(id))
		if err != nil {
			return j, err
		}
		defer release()
		p, err := s.GetPlatformDraft(ctx, scope, id)
		if err != nil {
			return j, err
		}
		if err = validateLink(p, d.MediaID, in.ConfirmedRevision); err != nil {
			return j, err
		}
		j.PlatformDraftID = id
		j.PlatformRevision = p.PushedRevision
		j.private.Confirmed = p.Revision
	} else if err = s.rejectUnlinkedPush(ctx, scope, d); err != nil {
		return j, err
	}
	if err = scope.Recheck(ctx); err != nil {
		return j, err
	}
	j.tenantID, j.appID, j.revision = scope.TenantID, scope.AppID, d.Revision
	j.MediaID, j.Articles, j.OperatorName = d.MediaID, d.Articles, access.Actor
	j.Status, j.SubmittedAt = "pending", now
	j.private.UserID, j.private.Binding, j.private.MCP = access.UserID, access.Binding, access.MCP
	if err = s.Jobs.create(ctx, &j); err != nil {
		return j, err
	}
	if j.ScheduledAt != nil {
		return j, nil
	}
	j, _, err = s.executePublication(ctx, scope, j)
	return j, err
}

type JobControl struct {
	Action      string     `json:"action"`
	Version     int        `json:"version"`
	ScheduledAt *time.Time `json:"scheduled_at"`
}

func (s *Service) ControlPublication(ctx context.Context, scope Scope, id int64, in JobControl) (PublishJob, error) {
	j, err := s.GetPublishJob(ctx, scope, id)
	if err != nil {
		return j, err
	}
	if !j.permits(ctx) {
		return PublishJob{}, provider.ErrForbidden
	}
	if j.Version != in.Version {
		return j, ErrPublishRace
	}
	now := time.Now().UTC()
	switch in.Action {
	case "reschedule", "cancel", "run":
		if j.Status != "pending" || j.ExecutedAt != nil {
			return j, ErrPublishRace
		}
		switch in.Action {
		case "cancel":
			j.Status = "canceled"
		case "run":
			j.private.Manual = true
			j.private.NextAt = &now
		default:
			if in.ScheduledAt == nil || !validSchedule(now, *in.ScheduledAt) {
				return j, invalidSchedule
			}
			when := in.ScheduledAt.UTC()
			j.private.Manual = false
			j.ScheduledAt = &when
			j.private.NextAt = &when
		}
	case "resume", "stop":
		if j.Status != "paused" {
			return j, ErrPublishRace
		}
		if in.Action == "stop" {
			j.end("已由操作人终止")
		} else {
			j.Status = "pending"
			j.private.Manual = true
			j.private.Retries = 0
			j.private.NextAt = &now
		}
	default:
		return j, InputError("无效的任务操作")
	}
	if err = scope.Recheck(ctx); err != nil {
		return j, err
	}
	return s.persist(ctx, j)
}

func (s *Service) persist(ctx context.Context, j PublishJob) (PublishJob, error) {
	ok, err := s.Jobs.save(ctx, &j)
	if err == nil && !ok {
		err = ErrPublishRace
	}
	return j, err
}

func (s *Service) prepareDelivery(ctx context.Context, scope Scope, j *PublishJob) error {
	if !j.permits(ctx) {
		return provider.ErrForbidden
	}
	if err := ValidateAudienceAccess(ctx, j.private.Audience); err != nil {
		return err
	}
	if j.private.Cursor == 0 {
		d, err := s.GetDraft(ctx, j.appID, j.MediaID)
		if err != nil {
			return err
		}
		if d.Revision != j.revision {
			return ErrRevision
		}
		id, current, err := s.PlatformDraftLink(ctx, scope, j.MediaID)
		if err != nil {
			return err
		}
		if id != j.PlatformDraftID || id != 0 && !current {
			return ErrManagedDraft
		}
		if id != 0 {
			p, err := s.Jobs.platformDraft(ctx, scope, id)
			if err != nil {
				return err
			}
			if p.PushedRevision != j.PlatformRevision || p.PublishJobID != j.ID {
				return ErrRevision
			}
		}
	}
	if j.Mode != "mass" {
		return nil
	}
	a := j.private.Audience
	// Once execution starts the remaining recipients are frozen, except for unsubscriptions.
	if len(j.Batches) > 0 && a.list() {
		a = Audience{Kind: "openids", OpenIDs: a.OpenIDs}
	}
	_, ids, err := s.ResolveAudience(ctx, scope, a)
	if err != nil {
		return err
	}
	if a.list() {
		if len(ids) < 2 {
			return InputError("剩余有效粉丝不足 2 人，请核对名单")
		}
		j.private.Audience.OpenIDs = ids
		parts := splitMass(len(ids))
		j.Planned = len(ids)
		for i := 0; i < j.private.Cursor; i++ {
			j.Planned += j.Batches[i].Planned
		}
		for k := range parts {
			parts[k].Index += j.private.Cursor
		}
		j.Batches = append(j.Batches[:j.private.Cursor], parts...)
	} else {
		n, err := s.FanEstimate(ctx, scope, a)
		if err != nil {
			return err
		}
		j.Planned = n
		j.Batches = []Batch{{Index: 1, Planned: j.Planned, Status: "pending"}}
	}
	return nil
}

func (s *Service) executePublication(ctx context.Context, scope Scope, j PublishJob) (PublishJob, bool, error) {
	if j.Status != "pending" {
		return j, false, ErrPublishRace
	}
	if err := s.prepareDelivery(ctx, scope, &j); err != nil {
		j.pause(deliveryReason(err))
		paused, saveErr := s.persist(ctx, j)
		return paused, false, saveErr
	}
	token, err := s.token(ctx, scope.AppID, true)
	if err == nil {
		err = scope.Recheck(ctx)
	}
	if err != nil {
		j.pause(deliveryReason(err))
		paused, saveErr := s.persist(ctx, j)
		return paused, false, saveErr
	}
	now := time.Now().UTC()
	j.Status = "submitting"
	j.FailureReason = ""
	j.SubmitCode = 0
	j.private.NextAt = &now
	if j.ExecutedAt == nil {
		j.ExecutedAt = &now
	}
	var mass wxopen.MassInput
	if j.Mode == "mass" {
		mass, err = j.massInput()
		if err != nil {
			j.pause(deliveryReason(err))
			paused, saveErr := s.persist(ctx, j)
			return paused, false, saveErr
		}
		j.currentBatch().Status = "submitting"
		// Separate the in-flight batch before sending. Unsubscribe events may
		// change either slice while the HTTP request is in progress.
		j.private.Sending = mass.OpenIDs
		j.private.Audience.OpenIDs = j.private.Audience.OpenIDs[len(mass.OpenIDs):]
	}
	// This version change claims the task before any irreversible request.
	j, err = s.persist(ctx, j)
	if err != nil {
		return j, false, err
	}
	result, err := s.submitClaimed(ctx, scope, j, token, mass)
	return result, true, err
}

func (s *Service) submitClaimed(ctx context.Context, scope Scope, j PublishJob, token string, mass wxopen.MassInput) (PublishJob, error) {
	var err error
	if j.Mode == "mass" {
		var ticket wxopen.MassTicket
		ticket, err = s.Wx.SendMass(ctx, token, mass)
		if err == nil && ticket.MsgID != "" {
			b := j.currentBatch()
			b.MsgID = string(ticket.MsgID)
			b.Status = "processing"
			if j.private.Cursor == 0 {
				j.MessageDataID = string(ticket.DataID)
			}
			j.Status = "processing"
		}
	} else {
		var ticket wxopen.OfficialPublishTicket
		ticket, err = s.Wx.SubmitOfficialPublish(ctx, token, j.MediaID)
		if err == nil && ticket.PublishID != "" {
			j.PublishID = string(ticket.PublishID)
			j.MessageDataID = string(ticket.MessageDataID)
			j.Status = "processing"
		}
	}
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
	defer cancel()
	switch j.Status {
	case "submitting":
		var apiErr *wxopen.APIError
		_ = errors.As(err, &apiErr)
		j.reject(apiErr)
	case "processing":
		j.pollLater()
	}
	j, err = s.saveSubmission(write, scope, j)
	if err != nil || j.Status != "processing" {
		return j, err
	}
	if j.Mode == "mass" {
		return s.applyEarlyReceipt(write, j)
	}
	if result, e := s.Wx.GetOfficialPublish(write, token, j.PublishID); e == nil && (result.PublishID == "" || string(result.PublishID) == j.PublishID) {
		return s.recordResult(write, j, result)
	}
	return j, nil
}

// Merge the receipt with concurrent unsubscribe or late callback updates.
// Retries below write to MySQL only, never to WeChat.
func (s *Service) saveSubmission(ctx context.Context, scope Scope, j PublishJob) (PublishJob, error) {
	for range 3 {
		finished := j
		if j.Status == "pending" || j.Status == "paused" {
			finished.private.Audience.OpenIDs = slices.Concat(j.private.Sending, j.private.Audience.OpenIDs)
		}
		finished.private.Sending = nil
		result, err := s.persist(ctx, finished)
		if !errors.Is(err, ErrPublishRace) {
			return result, err
		}
		current, err := s.Jobs.get(ctx, scope, j.ID)
		if err != nil {
			return j, err
		}
		if current.Status != "submitting" || j.private.Cursor != current.private.Cursor {
			return current, ErrPublishRace
		}
		j.Version = current.Version
		j.private.Sending = current.private.Sending
		j.private.Audience.OpenIDs = current.private.Audience.OpenIDs
		copy(j.Batches[:j.private.Cursor], current.Batches[:current.private.Cursor])
		j.Articles = current.Articles
	}
	return j, ErrPublishRace
}

func (j *PublishJob) pollLater() { t := time.Now().UTC().Add(time.Minute); j.private.NextAt = &t }
func deliveryReason(err error) string {
	var input InputError
	var api *wxopen.APIError
	switch {
	case errors.Is(err, ErrRevision):
		return "微信草稿或关联版本已变化，请核对后重新发起"
	case isMissingWechatDraft(err):
		return "微信草稿已不存在，请核对发布结果"
	case errors.As(err, &input):
		return string(input)
	case errors.As(err, &api):
		return fmt.Sprintf("微信接口异常（%d），请核对授权及额度", api.ErrCode)
	case errors.Is(err, provider.ErrForbidden), errors.Is(err, ErrPermission):
		return "创建人或公众号缺少所需权限"
	default:
		return "无法核对草稿、授权或受众，请稍后重试"
	}
}
