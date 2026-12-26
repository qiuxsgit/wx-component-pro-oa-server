// Package unionidentity stores identities observed within a single verified binding.
package unionidentity

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"gitee.com/qiuxsgit/wx-component-pro-common/idgen"
)

var ErrConflict = errors.New("微信身份信息冲突，请核实")

type Store struct {
	DB  *sql.DB
	IDs *idgen.Generator
}

type Scope struct {
	TenantID                               int64
	AppID, Ownership, BindingID, OpenAppID string
}

type Row struct {
	Scope
	OpenID, UnionID, Source string
}

const selectIdentity = `SELECT unionid,conflict FROM oa_union_identity
 WHERE binding_id=CAST(? AS SIGNED) AND openid=? AND tenant_id=? AND appid=? AND ownership_binding=? AND open_appid=?`

func (s Scope) args(openID string) []any {
	return []any{s.BindingID, openID, s.TenantID, s.AppID, s.Ownership, s.OpenAppID}
}

func (s *Store) Lookup(ctx context.Context, scope Scope, openID string) (string, error) {
	var value string
	var conflict bool
	err := s.DB.QueryRowContext(ctx, selectIdentity, scope.args(openID)...).Scan(&value, &conflict)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if conflict {
		return "", ErrConflict
	}
	return value, nil
}

// Save preserves the first value. The caller must commit even when conflict is true.
func (s *Store) Save(ctx context.Context, tx *sql.Tx, row Row) (bool, error) {
	if row.UnionID == "" {
		return false, nil
	}
	if strings.TrimSpace(row.UnionID) == "" {
		return false, errors.New("无效的微信身份信息")
	}
	args := row.args(row.OpenID)
	var value string
	var conflict bool
	// Avoid taking a gap lock on the first observation. A parallel first
	// insert must still be compared against the winning value.
	err := tx.QueryRowContext(ctx, selectIdentity, args...).Scan(&value, &conflict)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.IDs.Insert(ctx, "oa_union_identity", func(id int64) error {
			_, e := tx.ExecContext(ctx, `INSERT INTO oa_union_identity
 (binding_id,openid,tenant_id,appid,ownership_binding,open_appid,id,unionid,source)
 VALUES(?,?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE id=id`, append(args, id, row.UnionID, row.Source)...)
			return e
		})
		if err != nil {
			return false, err
		}
		err = tx.QueryRowContext(ctx, selectIdentity+" FOR UPDATE", args...).Scan(&value, &conflict)
	}
	if err != nil || conflict || value == row.UnionID {
		return conflict, err
	}
	_, err = tx.ExecContext(ctx, "UPDATE oa_union_identity SET conflict=1 WHERE binding_id=CAST(? AS SIGNED) AND openid=?", row.BindingID, row.OpenID)
	return true, err
}
