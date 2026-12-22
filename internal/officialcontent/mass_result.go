package officialcontent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func (r *Repository) attachBatch(ctx context.Context, tx *sql.Tx, j *PublishJob) error {
	b := j.currentBatch()
	if b == nil || b.MsgID == "" || j.Status != "processing" {
		return nil
	}
	id, err := r.ids.Next(ctx, "official_mass_batch")
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO official_mass_batch (id,appid,msg_id,job_id,batch_index) VALUES(?,?,?,?,?)
 ON DUPLICATE KEY UPDATE batch_index=COALESCE(batch_index,VALUES(batch_index)),job_id=COALESCE(job_id,VALUES(job_id))`, id, j.appID, b.MsgID, j.ID, b.Index)
	if err != nil {
		return err
	}
	var owner int64
	var index int
	err = tx.QueryRowContext(ctx, "SELECT job_id,batch_index FROM official_mass_batch WHERE appid=? AND msg_id=?", j.appID, b.MsgID).Scan(&owner, &index)
	if err == nil && (owner != j.ID || index != b.Index) {
		return ErrPublishRace
	}
	return err
}

// Allow the signed callback to win the race against the HTTP response. Store
// just the counts and article URLs, never recipient identifiers or raw XML.
func (s *Service) receiveMass(ctx context.Context, app string, raw []byte) error {
	m, err := parseMassEvent(raw)
	if err != nil {
		return err
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	id, err := s.Jobs.ids.Next(ctx, "official_mass_batch")
	if err != nil {
		return err
	}
	_, err = s.Jobs.db.ExecContext(ctx, `INSERT INTO official_mass_batch (id,appid,msg_id,receipt) VALUES (?,?,?,?)
 ON DUPLICATE KEY UPDATE receipt=COALESCE(receipt,VALUES(receipt))`, id, app, m.ID, data)
	if err != nil {
		return err
	}
	for range 3 {
		j, err := scanJob(s.Jobs.db.QueryRowContext(ctx, "SELECT "+jobColumns+" FROM official_publish_job WHERE appid=? AND id=(SELECT job_id FROM official_mass_batch WHERE appid=? AND msg_id=?)", app, app, m.ID))
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !j.massResult(m) {
			return nil
		}
		if _, err = s.persist(ctx, j); !errors.Is(err, ErrPublishRace) {
			return err
		}
	}
	return ErrPublishRace
}

func (s *Service) applyEarlyReceipt(ctx context.Context, j PublishJob) (PublishJob, error) {
	b := j.currentBatch()
	if b == nil || b.MsgID == "" {
		return j, nil
	}
	var data []byte
	err := s.Jobs.db.QueryRowContext(ctx, "SELECT receipt FROM official_mass_batch WHERE job_id=? AND batch_index=?", j.ID, b.Index).Scan(&data)
	if err != nil || len(data) == 0 {
		return j, err
	}
	var m massResult
	if err = json.Unmarshal(data, &m); err != nil {
		return j, err
	}
	if j.massResult(m) {
		return s.persist(ctx, j)
	}
	return j, nil
}

func (s *Service) refreshMass(ctx context.Context, j PublishJob) (PublishJob, error) {
	b := j.currentBatch()
	if b == nil || b.MsgID == "" || j.Status != "processing" {
		return j, nil
	}
	if result, err := s.applyEarlyReceipt(ctx, j); err != nil || result.Version != j.Version {
		return result, err
	}
	status, err := officialCall(ctx, s, j.appID, true, func(token string) (string, error) { return s.Wx.MassStatus(ctx, token, b.MsgID) })
	if err != nil {
		return j, err
	}
	switch status {
	case "SEND_SUCCESS", "SEND_FAIL", "DELETE":
		if j.massResult(massResult{ID: b.MsgID, Status: status}) {
			return s.persist(ctx, j)
		}
	}
	return j, nil
}

func (s *Service) ResolveMass(ctx context.Context, scope Scope, j PublishJob, msgID string) (PublishJob, error) {
	if !j.permits(ctx) || j.Mode != "mass" {
		return j, provider.ErrForbidden
	}
	if j.Status != "unknown" || j.currentBatch() == nil {
		return j, ErrPublishResolve
	}
	if err := scope.Recheck(ctx); err != nil {
		return j, err
	}
	if msgID == "" {
		j.end("人工核对为未发送，已终止剩余任务")
		return s.persist(ctx, j)
	}
	if n, e := strconv.ParseUint(msgID, 10, 64); e != nil || n == 0 {
		return j, InputError("请输入已受理的微信消息 ID")
	}
	status, err := officialCall(ctx, s, scope.AppID, true, func(token string) (string, error) { return s.Wx.MassStatus(ctx, token, msgID) })
	if err != nil {
		return j, err
	}
	if status != "SENDING" && status != "SEND_SUCCESS" && status != "SEND_FAIL" && status != "DELETE" {
		return j, ErrPublishResolve
	}
	b := j.currentBatch()
	b.MsgID = msgID
	b.Status = "processing"
	b.Reason = ""
	j.private.Sending = nil
	j.FailureReason = ""
	j.Status = "processing"
	j.pollLater()
	j, err = s.persist(ctx, j)
	if err != nil {
		return j, err
	}
	return s.refreshMass(ctx, j)
}

func (s *Service) DeletePublication(ctx context.Context, scope Scope, id int64, index int) (PublishJob, error) {
	unlock, err := s.lockDraft(ctx, scope.AppID, "delete:"+strconv.FormatInt(id, 10))
	if err != nil {
		return PublishJob{}, err
	}
	defer unlock()
	j, err := s.GetPublishJob(ctx, scope, id)
	if err != nil {
		return j, err
	}
	if (j.Status != "succeeded" && j.Status != "partial") || index < 0 || index > len(j.Articles) {
		return j, InputError("请选择已发布成功的图文")
	}
	if slices.Contains(j.DeletedIndexes, index) || len(j.DeletedIndexes) == len(j.Articles) {
		return j, nil
	}
	msg := ""
	if j.Mode == "mass" && len(j.Batches) > 0 && j.Batches[0].Status == "succeeded" {
		msg = j.Batches[0].MsgID
	}
	if err = s.deleteNews(ctx, scope, j.ArticleID, msg, index); err != nil {
		return j, err
	}
	// The destructive WeChat request has succeeded. Retry only our snapshot update.
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for range 3 {
		j.markDeleted(index)
		result, saveErr := s.persist(write, j)
		if !errors.Is(saveErr, ErrPublishRace) {
			return result, saveErr
		}
		j, err = s.Jobs.get(write, scope, id)
		if err != nil {
			return j, err
		}
	}
	return j, InputError("微信已确认删除，记录写回冲突，请核对微信已发布")
}

func (j *PublishJob) markDeleted(index int) {
	for i, a := range j.Articles {
		if (index == 0 || index == i+1) && !slices.Contains(j.DeletedIndexes, i+1) {
			a["is_deleted"] = json.RawMessage("1")
			j.DeletedIndexes = append(j.DeletedIndexes, i+1)
		}
	}
}

func (s *Service) deleteNews(ctx context.Context, scope Scope, article, msg string, index int) error {
	if err := ValidateAudienceAccess(ctx, Audience{Kind: "all"}); err != nil {
		return err
	}
	if index < 0 || article == "" && msg == "" {
		return InputError("请提供已发布图文标识")
	}
	if err := scope.Recheck(ctx); err != nil {
		return err
	}
	_, err := officialCall(ctx, s, scope.AppID, true, func(token string) (struct{}, error) {
		return struct{}{}, s.Wx.DeleteNews(ctx, token, article, msg, index)
	})
	return err
}

func (s *Service) DeleteArticle(ctx context.Context, scope Scope, article string, index int) error {
	if article == "" {
		return InputError("缺少已发布文章标识")
	}
	release, err := s.lockDraft(ctx, scope.AppID, "published:"+article)
	if err != nil {
		return err
	}
	defer release()
	group, err := s.GetPublished(ctx, scope.AppID, article)
	if err != nil {
		return err
	}
	if len(group.Articles) == 0 || index < 0 || index > len(group.Articles) {
		return InputError("请选择有效篇目")
	}
	j, err := scanJob(s.Jobs.db.QueryRowContext(ctx, "SELECT "+jobColumns+" FROM official_publish_job WHERE tenant_id=? AND appid=? AND payload->>'$.article_id'=? LIMIT 1", scope.TenantID, scope.AppID, article))
	if errors.Is(err, ErrNotFound) {
		access := provider.Current(ctx)
		now := time.Now().UTC()
		j = PublishJob{tenantID: scope.TenantID, appID: scope.AppID, revision: revision(article), Status: "succeeded", SubmittedAt: now, ArticleID: article, Articles: group.Articles, Delivery: Delivery{Mode: "publish", OperatorName: access.Actor}, private: taskData{Binding: access.Binding}}
		if err = s.Jobs.create(ctx, &j); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if !j.visible(ctx, scope) {
		return ErrNotFound
	}
	_, err = s.DeletePublication(ctx, scope, j.ID, index)
	return err
}
