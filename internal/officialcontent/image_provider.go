package officialcontent

import (
	"context"
	"strconv"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/aicredit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/oaedit"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

type imageProvider struct {
	call func(context.Context, string, any, any) error
}

func NewImageJobs(content *Service, client *provider.Client) ImageJobs {
	p := imageProvider{client.Call}
	return ImageJobs{
		Content: content, Credits: p,
		Model: func(ctx context.Context) (oaedit.SelectedImageModel, error) {
			return imageCall[oaedit.SelectedImageModel](ctx, p, "model", struct{}{})
		},
		Generate: func(ctx context.Context, in imageRun) (oaedit.GeneratedImage, error) {
			return imageCall[oaedit.GeneratedImage](ctx, p, "generate", in)
		},
		SubmitToAPIs: func(ctx context.Context, in imageRun) (oaedit.ToAPIsImageTask, error) {
			return imageCall[oaedit.ToAPIsImageTask](ctx, p, "submit", in)
		},
		QueryToAPIs: func(ctx context.Context, in imageRun) (oaedit.ToAPIsImageTask, error) {
			return imageCall[oaedit.ToAPIsImageTask](ctx, p, "query", in)
		},
		DownloadToAPIs: func(ctx context.Context, url string) ([]byte, error) {
			return imageCall[[]byte](ctx, p, "download", url)
		},
		CheckOwner: func(ctx context.Context, scope Scope) error {
			_, err := client.Account(ctx, strconv.FormatInt(scope.TenantID, 10), scope.AppID, "operations", "")
			return err
		},
	}
}

type imageRun struct {
	WorkspaceID, ActorID, JobID, EntryID int64
	AppID, Operation, Prompt, TaskID     string
	Deadline                             time.Time
	Model                                oaedit.SelectedImageModel
}

func (job ImageJob) run(scope Scope, actorID int64, model oaedit.SelectedImageModel) imageRun {
	model.Fragments = nil
	return imageRun{WorkspaceID: scope.TenantID, ActorID: actorID, JobID: job.ID, EntryID: job.creditID, AppID: scope.AppID,
		Operation: imageOperation(job.Purpose), Prompt: job.prompt, Deadline: job.deadline, Model: model}
}

func imageOperation(purpose string) string {
	if purpose == "cover" {
		return "generate_cover"
	}
	return "generate_image"
}

func imageCall[T any](ctx context.Context, p imageProvider, action string, input any) (T, error) {
	var out struct {
		Result T
		Error  string
	}
	if err := p.call(ctx, "images/"+action, input, &out); err != nil {
		if action == "submit" {
			return out.Result, oaedit.ErrToAPIsSubmissionUnknown
		}
		return out.Result, aicredit.ErrUnavailable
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
	case "input":
		return out.Result, aicredit.ErrInput
	case "insufficient":
		return out.Result, aicredit.ErrInsufficient
	case "duplicate":
		return out.Result, aicredit.ErrDuplicate
	case "started":
		return out.Result, aicredit.ErrAlreadyStarted
	case "rejected":
		return out.Result, oaedit.ErrToAPIsSubmissionRejected
	case "unknown":
		return out.Result, oaedit.ErrToAPIsSubmissionUnknown
	default:
		return out.Result, aicredit.ErrUnavailable
	}
}

func (p imageProvider) QuoteImage(ctx context.Context, id int64, spec oaedit.ImageSpec) (aicredit.ImageQuote, error) {
	return imageCall[aicredit.ImageQuote](ctx, p, "quote", struct {
		ModelID int64
		Spec    oaedit.ImageSpec
	}{id, spec})
}

func (p imageProvider) BeginImage(ctx context.Context, in aicredit.ImageBegin) (aicredit.Entry, error) {
	return imageCall[aicredit.Entry](ctx, p, "begin", in)
}

func (p imageProvider) FinishImage(ctx context.Context, in aicredit.ImageFinish) error {
	_, err := imageCall[struct{}](ctx, p, "finish", in)
	return err
}

func (p imageProvider) ImageCreditEntry(ctx context.Context, workspaceID, entryID int64) (aicredit.Entry, error) {
	return imageCall[aicredit.Entry](ctx, p, "entry", struct{ WorkspaceID, EntryID int64 }{workspaceID, entryID})
}
