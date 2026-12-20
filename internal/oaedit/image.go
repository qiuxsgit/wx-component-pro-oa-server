// Package oaedit holds the credential-free model data shared with the provider.
package oaedit

import (
	"encoding/json"
	"errors"
	"time"
)

const (
	TotalTimeout = 270 * time.Second
	ImageCount   = "image_count"
	ImageToken   = "image_token"
)

var (
	ErrModelNotFound            = errors.New("暂未配置可用的图片生成模型")
	ErrPriceUnavailable         = errors.New("图片模型价格不可用")
	ErrToAPIsSubmissionRejected = errors.New("图片生成请求被上游拒绝")
	ErrToAPIsSubmissionUnknown  = errors.New("图片生成提交结果不明")
)

type SelectedImageModel struct {
	ID, ProviderID                                       int64
	ProviderName, Name, Model, Markup, Platform, BaseURL string
	Spec                                                 ImageSpec
	InputTokens                                          int64
	Meter                                                string
	Digest                                               []byte
	CallbackURL                                          string
	Fragments                                            map[string]string
}

type ImageSpec struct {
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Quality string `json:"quality"`
}

type ImageUsage struct {
	InputImages      int64       `json:"input_images"`
	OutputImages     int64       `json:"output_images"`
	TextInput        int64       `json:"text_input"`
	ImageInput       int64       `json:"image_input"`
	CachedTextInput  int64       `json:"cached_text_input"`
	CachedImageInput int64       `json:"cached_image_input"`
	TextOutput       int64       `json:"text_output"`
	ImageOutput      int64       `json:"image_output"`
	OutputSizes      []ImageSpec `json:"output_sizes,omitempty"`
}

type GeneratedImage struct {
	Bytes       []byte
	Usage       *ImageUsage
	RequestID   string
	ServiceTier string
}

type ToAPIsImageTask struct {
	ID            string
	Model         string
	State         string
	ResultURL     string
	ErrorCode     string
	BillingStatus string
	Credits       string
	CostUSD       string
	Usage         json.RawMessage
	CreatedAt     int64
	FinishedAt    int64
	CompletedAt   int64
	ExpiresAt     int64
}
