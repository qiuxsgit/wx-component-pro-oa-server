package weboauth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"gitee.com/qiuxsgit/wx-component-pro-common/idgen"
)

var errUnionIDConflict = errors.New("oauth: conflicting UnionID")

type IdentitySQL struct {
	DB  *sql.DB
	IDs *idgen.Generator
}

// Save never replaces a known UnionID with missing data or a different UnionID.
func (r IdentitySQL) Save(ctx context.Context, id Identity) error {
	if id.OpenID == "" || len(id.OpenID) > 128 || id.UnionID != nil && len(*id.UnionID) > 128 {
		return errors.New("oauth: invalid WeChat identity")
	}
	for attempt := range 2 {
		err := r.save(ctx, id)
		var duplicate *mysql.MySQLError
		if attempt == 0 && errors.As(err, &duplicate) && duplicate.Number == 1062 && strings.Contains(duplicate.Message, "uk_oa_identity_app_open") {
			continue
		}
		return err
	}
	return errors.New("oauth: identity write failed")
}

func (r IdentitySQL) save(ctx context.Context, id Identity) error {
	now := time.Now().UTC()
	// Read first so normal updates don't consume a Redis ID. An absent row is
	// protected by the unique key; duplicate insert retries as an update.
	var known sql.NullString
	err := r.DB.QueryRowContext(ctx, `SELECT unionid FROM oa_wechat_identity WHERE appid=? AND openid=?`, id.AppID, id.OpenID).Scan(&known)
	if errors.Is(err, sql.ErrNoRows) {
		return r.IDs.Insert(ctx, "oa_wechat_identity", func(next int64) error {
			_, err := r.DB.ExecContext(ctx, `INSERT INTO oa_wechat_identity (id,appid,openid,unionid,created_at,updated_at) VALUES (?,?,?,?,?,?)`,
				next, id.AppID, id.OpenID, id.UnionID, now, now)
			return err
		})
	}
	if err != nil {
		return err
	}
	if id.UnionID == nil {
		_, err := r.DB.ExecContext(ctx, `UPDATE oa_wechat_identity SET updated_at=? WHERE appid=? AND openid=?`, now, id.AppID, id.OpenID)
		return err
	}
	if known.Valid && known.String != *id.UnionID {
		return errUnionIDConflict
	}
	// At most one concurrent update can fill a NULL value with a different ID.
	if _, err := r.DB.ExecContext(ctx, `UPDATE oa_wechat_identity SET unionid=?,updated_at=? WHERE appid=? AND openid=? AND (unionid IS NULL OR unionid=?)`,
		id.UnionID, now, id.AppID, id.OpenID, id.UnionID); err != nil {
		return err
	}
	var stored string
	if err := r.DB.QueryRowContext(ctx, `SELECT unionid FROM oa_wechat_identity WHERE appid=? AND openid=?`, id.AppID, id.OpenID).Scan(&stored); err != nil {
		return err
	}
	if stored != *id.UnionID {
		return errUnionIDConflict
	}
	return nil
}
