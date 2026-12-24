package officialcontent

import (
	"context"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/aicredit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/gfs"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/oaedit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

type imageProvider struct {
	call func(context.Context, string, any, any) error
}

func NewImageJobs(content *Service, client *provider.Client) ImageJobs {
	return ImageJobs{Content: content, provider: imageProvider{client.Call}}
}

type imageRequest struct {
	WorkspaceID int64  `json:"workspace_id,string"`
	AppID       string `json:"app_id"`
	ActorID     int64  `json:"actor_id,string"`
	Purpose     string `json:"purpose,omitempty"`
	Prompt      string `json:"prompt,omitempty"`
	RequestID   string `json:"request_id,omitempty"`
	QuoteID     string `json:"quote_id,omitempty"`
	Points      *int64 `json:"points,string,omitempty"`
	JobID       int64  `json:"job_id,string,omitempty"`
}

type imageResult struct {
	ID             int64     `json:"id,string"`
	State          string    `json:"state"`
	FrozenPoints   int64     `json:"frozen_points,string"`
	ChargedPoints  int64     `json:"charged_points,string"`
	BillingPending bool      `json:"billing_pending"`
	Failure        string    `json:"error"`
	File           imageFile `json:"file"`
}

type imageFile struct {
	Origin      string `json:"origin"`
	ID          string `json:"id"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

func (p imageProvider) quote(ctx context.Context, s Scope, actor int64, in ImageJobInput) (ImageQuote, error) {
	return imageCall[ImageQuote](ctx, p, "quote", imageRequest{WorkspaceID: s.TenantID, AppID: s.AppID, ActorID: actor, Purpose: in.Purpose, Prompt: in.Prompt})
}

func (p imageProvider) create(ctx context.Context, s Scope, actor int64, in ImageJobInput) (imageResult, error) {
	return imageCall[imageResult](ctx, p, "jobs", imageRequest{WorkspaceID: s.TenantID, AppID: s.AppID, ActorID: actor, Purpose: in.Purpose, Prompt: in.Prompt, RequestID: in.RequestID, QuoteID: in.QuoteID, Points: in.Points})
}

func (p imageProvider) query(ctx context.Context, s Scope, actor, id int64, request string) (imageResult, error) {
	if id != 0 {
		request = ""
	}
	return imageCall[imageResult](ctx, p, "jobs/query", imageRequest{WorkspaceID: s.TenantID, AppID: s.AppID, ActorID: actor, JobID: id, RequestID: request})
}

func imageCall[T any](ctx context.Context, p imageProvider, action string, in imageRequest) (T, error) {
	var out struct {
		Result T
		Error  string
	}
	if err := p.call(ctx, "images/"+action, in, &out); err != nil {
		return out.Result, err
	}
	switch out.Error {
	case "":
		return out.Result, nil
	case "quote_changed":
		return out.Result, aicredit.ErrQuoteChanged
	case "model":
		return out.Result, oaedit.ErrModelNotFound
	case "price":
		return out.Result, oaedit.ErrPriceUnavailable
	case "prompt":
		return out.Result, oaedit.ErrPromptMissing
	case "storage":
		return out.Result, gfs.ErrNotConfigured
	case "not_found":
		return out.Result, ErrNotFound
	case "input":
		return out.Result, aicredit.ErrInput
	case "insufficient":
		return out.Result, aicredit.ErrInsufficient
	case "duplicate":
		return out.Result, aicredit.ErrDuplicate
	default:
		return out.Result, aicredit.ErrUnavailable
	}
}
