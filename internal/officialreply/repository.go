package officialreply

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"gitee.com/qiuxsgit/wx-component-pro-common/idgen"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/database"
)

var ErrConflict = errors.New("规则已被其他成员修改，请刷新后重试")

type Repository struct {
	db  *sql.DB
	ids *idgen.Generator
}

func NewRepository(db *sql.DB, ids *idgen.Generator) *Repository { return &Repository{db, ids} }

// 归属变化后即使绑定回原空间，也不能恢复之前的规则。
const scopeWhere = " WHERE tenant_id=? AND authorizer_appid=? AND ownership_binding=?"

func (r *Repository) Get(ctx context.Context, tid int64, app, binding string) (Config, error) {
	var cfg Config
	var raw []byte
	err := r.db.QueryRowContext(ctx, "SELECT version,enabled,rules FROM official_reply"+scopeWhere, tid, app, binding).Scan(&cfg.Version, &cfg.Enabled, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Config{Enabled: true, Rules: []Rule{}}, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &cfg.Rules)
	}
	return cfg, err
}

func (r *Repository) Live(ctx context.Context, tid int64, app, binding string) (Config, error) {
	cfg, err := r.Get(ctx, tid, app, binding)
	if !cfg.Enabled || cfg.Version == 0 {
		return Config{}, err
	}
	return cfg, err
}

func (r *Repository) Save(ctx context.Context, tid int64, app, binding string, cfg Config) (Config, error) {
	raw, err := json.Marshal(cfg.Rules)
	if err != nil {
		return Config{}, err
	}
	if cfg.Version == 0 {
		err = r.ids.Insert(ctx, "official_reply", func(id int64) error {
			_, err := r.db.ExecContext(ctx, "INSERT INTO official_reply(id,tenant_id,authorizer_appid,ownership_binding,version,enabled,rules) VALUES(?,?,?,?,1,?,?)", id, tid, app, binding, cfg.Enabled, raw)
			return err
		})
		if database.IsDuplicateKey(err, "uk_official_reply_binding") {
			return Config{}, ErrConflict
		}
		if err != nil {
			return Config{}, err
		}
	} else {
		result, err := r.db.ExecContext(ctx, "UPDATE official_reply SET version=version+1,enabled=?,rules=?"+scopeWhere+" AND version=?", cfg.Enabled, raw, tid, app, binding, cfg.Version)
		if err != nil {
			return Config{}, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return Config{}, err
		}
		if count == 0 {
			return Config{}, ErrConflict
		}
	}
	cfg.Version++
	return cfg, nil
}
