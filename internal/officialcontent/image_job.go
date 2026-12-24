package officialcontent

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/aicredit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/database"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

type ImageJobs struct {
	Content  *Service
	provider imageProvider
}

type ImageJobInput struct {
	DraftID   int64  `json:"draft_id,string"`
	ArticleID string `json:"article_id"`
	Purpose   string `json:"purpose"`
	Prompt    string `json:"prompt"`
	QuoteID   string `json:"quote_id"`
	RequestID string `json:"request_id"`
	Points    *int64 `json:"points,string"`
}

type ImageQuote struct {
	aicredit.ImageQuote
	QuoteID   string `json:"quote_id"`
	ModelName string `json:"model_name"`
}

type ImageJob struct {
	ID             int64  `json:"id,string"`
	DraftID        int64  `json:"draft_id,string"`
	ArticleID      string `json:"article_id"`
	Purpose        string `json:"purpose"`
	State          string `json:"state"`
	AssetID        int64  `json:"asset_id,string,omitempty"`
	FetchURL       string `json:"fetch_url,omitempty"`
	FrozenPoints   int64  `json:"frozen_points,string"`
	ChargedPoints  int64  `json:"charged_points,string"`
	BillingPending bool   `json:"billing_pending,omitempty"`
	Failure        string `json:"error,omitempty"`

	fingerprint string
	actorID     int64
	requestID   string
	remoteID    int64
}

var imageRequestID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (j ImageJobs) prepare(ctx context.Context, s Scope, in *ImageJobInput) error {
	in.Prompt = strings.TrimSpace(in.Prompt)
	if in.DraftID <= 0 || in.ArticleID == "" || in.Purpose != "cover" && in.Purpose != "body" {
		return InputError("请选择已保存的文章与生图用途")
	}
	if in.Prompt == "" || len(in.Prompt) > 2400 {
		return InputError("请输入不超过 2400 字节的图片描述")
	}
	draft, err := j.Content.GetPlatformDraft(ctx, s, in.DraftID)
	if err != nil {
		return err
	}
	if draft.Locked || platformPublishing(draft.WechatState) {
		return ErrDraftBusy
	}
	if !slices.ContainsFunc(draft.Articles, func(article PlatformArticle) bool { return article.ID == in.ArticleID }) {
		return ErrNotFound
	}
	return nil
}

func (j ImageJobs) Quote(ctx context.Context, s Scope, actor int64, in ImageJobInput) (ImageQuote, error) {
	if err := j.prepare(ctx, s, &in); err != nil {
		return ImageQuote{}, err
	}
	return j.provider.quote(ctx, s, actor, in)
}

func (j ImageJobs) Start(ctx context.Context, s Scope, actor int64, in ImageJobInput) (ImageJob, error) {
	if !imageRequestID.MatchString(in.RequestID) || in.QuoteID == "" || in.Points == nil || *in.Points < 0 {
		return ImageJob{}, InputError("请重新确认图片生成报价")
	}
	if err := j.prepare(ctx, s, &in); err != nil {
		return ImageJob{}, err
	}
	if err := s.Recheck(ctx); err != nil {
		return ImageJob{}, err
	}
	fingerprint := revision([]string{s.AppID, strconv.FormatInt(in.DraftID, 10), in.ArticleID, in.Purpose, in.Prompt})
	job := ImageJob{DraftID: in.DraftID, ArticleID: in.ArticleID, Purpose: in.Purpose, actorID: actor, requestID: in.RequestID, fingerprint: fingerprint}
	r := j.Content.Jobs
	if err := r.insertImageJob(ctx, s, &job); err != nil {
		if !database.IsDuplicateKey(err, "uk_image_link_request") {
			return ImageJob{}, err
		}
		job, err = r.imageJobByKey(ctx, s, actor, in.RequestID)
		if err != nil {
			return ImageJob{}, err
		}
		if job.fingerprint != fingerprint {
			return ImageJob{}, aicredit.ErrDuplicate
		}
		found, err := j.refresh(ctx, s, job)
		if job.remoteID != 0 || !errors.Is(err, ErrNotFound) {
			return found, err
		}
	}
	result, err := j.provider.create(ctx, s, actor, in)
	if errors.Is(err, provider.ErrUnavailable) {
		// The provider may have accepted the job before the connection broke.
		found, queryErr := j.refresh(ctx, s, job)
		if errors.Is(queryErr, ErrNotFound) {
			return ImageJob{}, err
		}
		return found, queryErr
	}
	if err != nil {
		return ImageJob{}, err
	}
	return j.apply(ctx, s, job, result)
}

func (j ImageJobs) Get(ctx context.Context, s Scope, id int64) (ImageJob, error) {
	job, err := j.Content.Jobs.imageJob(ctx, s, id)
	if err != nil {
		return ImageJob{}, err
	}
	return j.refresh(ctx, s, job)
}

func (j ImageJobs) List(ctx context.Context, s Scope, draftID int64, articleID string) ([]ImageJob, error) {
	if draftID <= 0 || articleID == "" {
		return nil, InputError("请选择已保存的文章")
	}
	items, err := j.Content.Jobs.listImageJobs(ctx, s, draftID, articleID)
	if err != nil {
		return nil, err
	}
	jobs := items[:0]
	for _, job := range items {
		current, err := j.refresh(ctx, s, job)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		current.FetchURL = "" // History uses stable asset previews.
		jobs = append(jobs, current)
	}
	return jobs, nil
}
