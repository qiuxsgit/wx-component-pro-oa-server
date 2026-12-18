package weboauth

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

type RedisStore struct{ Client *redis.Client }

const statePrefix = "wxcp:oa:oauth:"

func (r RedisStore) Put(ctx context.Context, key string, raw []byte, ttl time.Duration) error {
	ok, err := r.Client.SetNX(ctx, statePrefix+key, raw, ttl).Result()
	if err == nil && !ok {
		return errors.New("oauth: state collision")
	}
	return err
}

func (r RedisStore) Read(ctx context.Context, key string) ([]byte, error) {
	raw, err := r.Client.Get(ctx, statePrefix+key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, ErrGrant
	}
	return raw, err
}

var consumeScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
    return redis.call('DEL', KEYS[1])
end
return 0
`)

func (r RedisStore) Consume(ctx context.Context, key string, raw []byte) (bool, error) {
	n, err := consumeScript.Run(ctx, r.Client, []string{statePrefix + key}, raw).Int()
	return n == 1, err
}
