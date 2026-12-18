// Package jssdk signs an allowed page using a current WeChat jsapi ticket.
package jssdk

import (
	"context"
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- WeChat JS-SDK explicitly requires SHA-1.
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/openkey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

var ErrURL = errors.New("jssdk: invalid page URL")

type Platform interface {
	Account(context.Context, string, string, string, string) (provider.Authorization, error)
	Token(context.Context, string, string, string) (string, error)
}

type Tickets interface {
	Get(context.Context, string, func(context.Context) (string, time.Duration, error)) (string, error)
}

type Service struct {
	Platform Platform
	Tickets  Tickets
	Fetch    func(context.Context, string) (string, time.Duration, error)
	Keys     interface {
		Active(context.Context, string) (openkey.Key, error)
	}
}

type Result struct {
	AppID     string `json:"appId"`
	Time      int64  `json:"timestamp"`
	Nonce     string `json:"nonceStr"`
	Signature string `json:"signature"`
}

func (s Service) Sign(ctx context.Context, key openkey.Key, page string) (Result, error) {
	if !key.JSSDK {
		return Result{}, provider.ErrForbidden
	}
	origin := openkey.Origin(page, false)
	if origin == "" {
		return Result{}, ErrURL
	}
	if !slices.Contains(key.Origins, origin) {
		return Result{}, provider.ErrForbidden
	}
	if _, err := s.Platform.Account(ctx, key.TenantID, key.AppID, "jssdk", key.Binding); err != nil {
		return Result{}, err
	}
	ticket, err := s.Tickets.Get(ctx, key.AppID+":"+key.Binding, func(ctx context.Context) (string, time.Duration, error) {
		token, err := s.Platform.Token(ctx, key.TenantID, key.AppID, key.Binding)
		if err != nil {
			return "", 0, err
		}
		return s.Fetch(ctx, token)
	})
	if err != nil {
		return Result{}, err
	}
	if _, err := s.Keys.Active(ctx, key.AccessKey); err != nil {
		return Result{}, err
	}
	// A refresh may take seconds, and authorization can change while in flight.
	if _, err := s.Platform.Account(ctx, key.TenantID, key.AppID, "jssdk", key.Binding); err != nil {
		return Result{}, err
	}
	nonce, now := rand.Text(), time.Now().Unix()
	return Result{AppID: key.AppID, Time: now, Nonce: nonce, Signature: signature(ticket, nonce, now, page)}, nil
}

func signature(ticket, nonce string, stamp int64, page string) string {
	input := "jsapi_ticket=" + ticket + "&noncestr=" + nonce + "&timestamp=" + strconv.FormatInt(stamp, 10) + "&url=" + page
	digest := sha1.Sum([]byte(input)) // #nosec G401 -- prescribed wire algorithm, not the AccessKey HMAC.
	return hex.EncodeToString(digest[:])
}
