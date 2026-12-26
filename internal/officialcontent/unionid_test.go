package officialcontent

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gitee.com/qiuxsgit/wx-component-pro-common/idgen"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/unionidentity"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

type lookupDB struct {
	unchangedFanDB
	value               string
	conflict, committed bool
}

func (d *lookupDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *lookupDB) Begin() (driver.Tx, error)                    { return d, nil }
func (d *lookupDB) Commit() error                                { d.committed = true; return nil }
func (d *lookupDB) Incr(context.Context, string) (int64, error)  { return 1, nil }
func (d *lookupDB) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if !strings.Contains(q, "FROM oa_union_identity") || args[1].Value != "o" || args[2].Value != int64(17) || args[3].Value != "wx1" || args[4].Value != "11" || args[5].Value != "wxOpen" {
		return nil, fmt.Errorf("wrong lookup scope")
	}
	if d.value == "" {
		return &fanFixtureRows{}, nil
	}
	return &fanFixtureRows{values: []driver.Value{d.value, d.conflict}}, nil
}
func (d *lookupDB) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if !strings.Contains(q, "INSERT INTO oa_union_identity") || args[0].Value != "2" || args[1].Value != "o" {
		return nil, fmt.Errorf("unexpected write")
	}
	d.value = args[7].Value.(string)
	return driver.RowsAffected(1), nil
}

func TestUnionIDLookup(t *testing.T) {
	const good = `{"subscribe":1,"openid":"o","unionid":"U"}`
	client := fanUnionClient(t)
	for _, tc := range []struct {
		name, local, profile, want string
		wantErr                    error
	}{
		{"hit", "U", "", "U", nil},
		{"conflict", "U", "", "", unionidentity.ErrConflict},
		{"forbidden", "", "", "", ErrPermission},
		{"wxDenied", "", `{"errcode":48001}`, "", ErrPermission},
		{"wxFailure", "", `{"errcode":-1}`, "", provider.ErrUnavailable},
		{"unsubscribed", "", `{"subscribe":0,"unionid":"ignore"}`, "", nil},
		{"noUnion", "", `{"subscribe":1,"openid":"o"}`, "", nil},
		{"mismatch", "", `{"subscribe":1,"openid":"O","unionid":"U"}`, "", provider.ErrUnavailable},
		{"rebind", "", good, "", ErrUnionBindingChanged},
		{"save", "", good, "U", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			a, err := client.AccountAccess(t.Context(), 17, "wx1", "11")
			if err != nil {
				t.Fatal(err)
			}
			if tc.profile == "" {
				a.Verified = false
				a.FuncIDs = nil
			}
			if tc.name == "rebind" {
				a.OpenAccount.BindingID = "1"
			}
			if tc.name == "save" {
				a.FuncIDs = []int{100}
			}
			wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.profile == "" || r.URL.Path != "/cgi-bin/user/info" || r.URL.Query().Get("openid") != "o" {
					t.Error("unexpected WeChat call")
				}
				_, _ = io.WriteString(w, tc.profile)
			}))
			defer wx.Close()
			fixture := &lookupDB{value: tc.local, conflict: tc.name == "conflict"}
			db := sql.OpenDB(fixture)
			defer db.Close() //nolint:errcheck // Test fixture.
			s := New(Deps{Unions: &unionidentity.Store{DB: db, IDs: idgen.New(fixture, 1, 1)}, Tokens: publishTestAccount{}, Wx: wxopen.NewClient(wxopen.WithBaseURL(wx.URL))})
			got, err := s.LookupUnionID(provider.WithAccess(t.Context(), a), Scope{TenantID: 17, AppID: "wx1"}, "o")
			if tc.profile != "" && calls.Load() != 1 {
				t.Fatalf("WeChat calls = %d, want 1", calls.Load())
			}
			wantStored := tc.local
			if tc.name == "save" {
				wantStored = "U"
			}
			if got != tc.want || !errors.Is(err, tc.wantErr) || fixture.committed != (tc.name == "save") || fixture.value != wantStored {
				t.Fatalf("unexpected lookup or persistence: %v", err)
			}
			if tc.name == "unsubscribed" {
				if _, err := s.Wx.FanProfile(t.Context(), "token", "o"); err == nil {
					t.Fatal("fan sync accepted missing OpenID")
				}
			}
		})
	}
}
