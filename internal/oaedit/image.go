// Package oaedit reports image configuration errors returned by the provider.
package oaedit

import "errors"

var (
	ErrModelNotFound    = errors.New("暂未配置可用的图片生成模型")
	ErrPriceUnavailable = errors.New("图片模型价格不可用")
	ErrPromptMissing    = errors.New("生图提示词未配置，请联系管理员补齐")
)
