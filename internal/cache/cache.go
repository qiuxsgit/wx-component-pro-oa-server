package cache

import (
	"context"
	"errors"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

type Cache interface {
	SetNX(context.Context, string, string, time.Duration) (bool, error)
	ReleaseLock(context.Context, string, string) error
}

type Redis struct{ Client *redis.Client }

func NewRedisClient(addr string) (*redis.Client, error) {
	var db int
	if value := os.Getenv("REDIS_DB"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return nil, errors.New("REDIS_DB 必须是非负整数")
		}
		db = n
	}
	return redis.NewClient(&redis.Options{Addr: addr, Password: os.Getenv("REDIS_PASSWORD"), DB: db}), nil
}

func (r Redis) SetNX(ctx context.Context, key, token string, ttl time.Duration) (bool, error) {
	return r.Client.SetNX(ctx, key, token, ttl).Result()
}

var release = redis.NewScript("if redis.call('get', KEYS[1]) == ARGV[1] then return redis.call('del', KEYS[1]) else return 0 end")

func (r Redis) ReleaseLock(ctx context.Context, key, token string) error {
	return release.Run(ctx, r.Client, []string{key}, token).Err()
}

type lock struct {
	token string
	until time.Time
}

type Local struct {
	mu     sync.Mutex
	locks  map[string]lock
	counts map[string]int64
}

func NewLocal() *Local { return &Local{locks: make(map[string]lock), counts: make(map[string]int64)} }
func (l *Local) SetNX(_ context.Context, key, token string, ttl time.Duration) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Now().Before(l.locks[key].until) {
		return false, nil
	}
	l.locks[key] = lock{token, time.Now().Add(ttl)}
	return true, nil
}

func (l *Local) ReleaseLock(_ context.Context, key, token string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.locks[key].token == token {
		delete(l.locks, key)
	}
	return nil
}

func (l *Local) Incr(_ context.Context, key string) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.counts[key]++
	return l.counts[key], nil
}
