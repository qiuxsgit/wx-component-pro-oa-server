// Package aicredit uses provider-owned image reservations and settlement.
package aicredit

import "errors"

var (
	ErrUnavailable  = errors.New("公众号 AI 计费暂未配置")
	ErrQuoteChanged = errors.New("图片生成报价已变化，请重新确认")
	ErrInput        = errors.New("请填写有效的 AI 额度信息")
	ErrInsufficient = errors.New("工作空间 AI 点数不足")
	ErrDuplicate    = errors.New("该请求编号已用于其他操作")
)

type ImageQuote struct {
	Points  int64  `json:"points,string"`
	Exact   bool   `json:"exact"`
	Enabled bool   `json:"enabled"`
	PriceID int64  `json:"price_id,string"`
	Meter   string `json:"meter"`
}
