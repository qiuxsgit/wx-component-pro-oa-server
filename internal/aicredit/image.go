// Package aicredit uses provider-owned image reservations and settlement.
package aicredit

import (
	"errors"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/oaedit"
)

var (
	ErrUnavailable    = errors.New("公众号 AI 计费暂未配置")
	ErrAlreadyStarted = errors.New("该 AI 操作已提交")
	ErrInput          = errors.New("请填写有效的 AI 额度信息")
	ErrInsufficient   = errors.New("工作空间 AI 点数不足")
	ErrDuplicate      = errors.New("该请求编号已用于其他操作")
)

const (
	Running  = "running"
	Pending  = "pending"
	Settled  = "settled"
	Released = "released"
)

type ImageBegin struct {
	WorkspaceID, ActorID, ModelID                        int64
	RequestKey, Fingerprint, AppID, ModelName, Operation string
	Deadline                                             time.Time
	Spec                                                 oaedit.ImageSpec
	ConfirmedPoints                                      int64
}
type Entry struct {
	ID         int64  `json:"id,string"`
	ModelID    int64  `json:"model_id,string"`
	DeadlineAt int64  `json:"deadline_at"`
	State      string `json:"state"`
	Held       int64  `json:"held,string"`
	Points     int64  `json:"points,string"`
	Stages     []struct {
		ImageSpec *oaedit.ImageSpec `json:"image_spec"`
	} `json:"stages"`
}

var ErrQuoteChanged = errors.New("图片生成的点数已变化，请重新确认")

type ImageQuote struct {
	Points  int64  `json:"points,string"`
	Exact   bool   `json:"exact"`
	Enabled bool   `json:"enabled"`
	PriceID int64  `json:"price_id,string"`
	Meter   string `json:"meter"`
}

type ImageDisposition string

const (
	ImageCharge  ImageDisposition = "charge"
	ImageRelease ImageDisposition = "release"
	ImageReview  ImageDisposition = "review"
)

type ImageFinish struct {
	WorkspaceID int64
	EntryID     int64
	Usage       *oaedit.ImageUsage
	Disposition ImageDisposition `json:",omitempty"`
	RequestID   string
	ServiceTier string
	FinishedAt  time.Time
}
