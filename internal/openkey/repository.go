package openkey

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"gitee.com/qiuxsgit/wx-component-pro-common/idgen"
)

type SQLStore struct {
	DB  *sql.DB
	IDs *idgen.Generator
}

type RedisCounter struct{ Client *redis.Client }

func (r RedisCounter) Incr(ctx context.Context, key string) (int64, error) {
	return r.Client.Incr(ctx, key).Result()
}

func (r RedisCounter) ClaimNonce(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	return r.Client.SetNX(ctx, "wxcp:oa:nonce:"+key, 1, ttl).Result()
}

const columns = `id,tenant_id,appid,access_key,name,oauth,jssdk,callback_url,allowed_origins,expires_at,revoked_at,created_at,secret_enc,ownership_binding`

func (r SQLStore) Insert(ctx context.Context, k *Key, operator string) error {
	origins, err := json.Marshal(k.Origins)
	if err != nil {
		return err
	}
	return r.IDs.Insert(ctx, "oa_access_key", func(id int64) error {
		k.ID = strconv.FormatInt(id, 10)
		_, err := r.DB.ExecContext(ctx, `INSERT INTO oa_access_key (`+columns+`,created_by) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, k.TenantID, k.AppID, k.AccessKey, k.Name, k.OAuth, k.JSSDK, k.CallbackURL, origins, k.ExpiresAt, nil, k.CreatedAt, k.secret, k.Binding, operator)
		return err
	})
}

func scanKey(row interface{ Scan(...any) error }) (Key, error) {
	var k Key
	var origins []byte
	if err := row.Scan(&k.ID, &k.TenantID, &k.AppID, &k.AccessKey, &k.Name, &k.OAuth, &k.JSSDK, &k.CallbackURL, &origins, &k.ExpiresAt, &k.RevokedAt, &k.CreatedAt, &k.secret, &k.Binding); err != nil {
		return Key{}, err
	}
	return k, json.Unmarshal(origins, &k.Origins)
}

func (r SQLStore) List(ctx context.Context, tid, appID string) ([]Key, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT `+columns+` FROM oa_access_key WHERE tenant_id=? AND appid=? ORDER BY created_at DESC, id DESC`, tid, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // read-only cursor
	result := []Key{}
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		k.secret = ""
		result = append(result, k)
	}
	return result, rows.Err()
}

func (r SQLStore) Find(ctx context.Context, rawKey string) (Key, error) {
	k, err := scanKey(r.DB.QueryRowContext(ctx, `SELECT `+columns+` FROM oa_access_key WHERE access_key=?`, rawKey))
	if errors.Is(err, sql.ErrNoRows) {
		return Key{}, ErrNotFound
	}
	return k, err
}

func (r SQLStore) Revoke(ctx context.Context, tid, appID, operator, id string, at time.Time) error {
	var found int64
	err := r.DB.QueryRowContext(ctx, `SELECT id FROM oa_access_key WHERE id=? AND tenant_id=? AND appid=?`, id, tid, appID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	_, err = r.DB.ExecContext(ctx, `UPDATE oa_access_key SET revoked_at=?,revoked_by=? WHERE id=? AND tenant_id=? AND appid=? AND revoked_at IS NULL`, at, operator, found, tid, appID)
	return err
}
