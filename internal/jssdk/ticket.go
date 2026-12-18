package jssdk

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/redis/go-redis/v9"
)

var errTicket = errors.New("jssdk: WeChat ticket unavailable")

type RedisTickets struct{ Client *redis.Client }

var release = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
    return redis.call('DEL', KEYS[1])
end
return 0
`)

func (r RedisTickets) Get(ctx context.Context, appID string, fetch func(context.Context) (string, time.Duration, error)) (string, error) {
	key := "wxcp:oa:jssdk:ticket:" + appID
	lock := key + ":refresh"
	owner := rand.Text()
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	for {
		value, err := r.Client.Get(ctx, key).Result()
		if err == nil && value != "" {
			return value, nil
		}
		if err != nil && !errors.Is(err, redis.Nil) {
			return "", err
		}
		held, err := r.Client.SetNX(ctx, lock, owner, 20*time.Second).Result()
		if err != nil {
			return "", err
		}
		if held {
			defer func() {
				releaseCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
				defer stop()
				// Failure leaves the lease to expire; never delete someone else's lock.
				_ = release.Run(releaseCtx, r.Client, []string{lock}, owner).Err() //nolint:errcheck
			}()
			if value, err := r.Client.Get(ctx, key).Result(); err == nil && value != "" {
				return value, nil
			} else if err != nil && !errors.Is(err, redis.Nil) {
				return "", err
			}
			value, ttl, err := fetch(ctx)
			if err != nil {
				return "", err
			}
			if value == "" || ttl <= 0 {
				return "", errTicket
			}
			refreshEarly := min(ttl/10, time.Minute)
			if err := r.Client.Set(ctx, key, value, ttl-refreshEarly).Err(); err != nil {
				return "", err
			}
			return value, nil
		}
		timer := time.NewTimer(75 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
	}
}

// WeChatTicketClient calls WeChat itself, not the page whose URL is signed.
func WeChatTicketClient() func(context.Context, string) (string, time.Duration, error) {
	hc := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, token string) (string, time.Duration, error) {
		q := url.Values{"access_token": {token}, "type": {"jsapi"}}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.weixin.qq.com/cgi-bin/ticket/getticket?"+q.Encode(), nil)
		if err != nil {
			return "", 0, errTicket
		}
		resp, err := hc.Do(req)
		if err != nil {
			return "", 0, errTicket
		}
		defer resp.Body.Close() //nolint:errcheck // read-only response body
		var out struct {
			Code    int64  `json:"errcode"`
			Ticket  string `json:"ticket"`
			Expires int64  `json:"expires_in"`
		}
		if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out) != nil ||
			out.Code != 0 || out.Ticket == "" || out.Expires <= 0 || out.Expires > 86400 {
			return "", 0, errTicket
		}
		return out.Ticket, time.Duration(out.Expires) * time.Second, nil
	}
}
