package wxopen

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
)

// Datacube reports people, not page views. Missing measurements remain absent.
type Metrics struct {
	Date      string       `json:"stat_date,omitempty"`
	Read      *int         `json:"read_user,omitempty"`
	Share     *int         `json:"share_user,omitempty"`
	Collect   *int         `json:"collection_user,omitempty"`
	Comments  *int         `json:"comment_count,omitempty"`
	Posts     *int         `json:"send_page_count,omitempty"`
	Subscribe *int         `json:"read_subscribe_user,omitempty"`
	Finish    *float64     `json:"read_finish_rate,omitempty"`
	Minutes   *float64     `json:"read_avg_activetime,omitempty"`
	Sources   []ReadSource `json:"read_user_source,omitempty"`
}
type ReadSource struct {
	Name  string `json:"scene_desc"`
	Count *int   `json:"user_count"`
}
type AnalyticsRow struct {
	UserSource  *int      `json:"user_source,omitempty"`
	NewUser     *int      `json:"new_user,omitempty"`
	CancelUser  *int      `json:"cancel_user,omitempty"`
	Date        string    `json:"ref_date"`
	MsgID       string    `json:"msgid"`
	Title       string    `json:"title"`
	PublishType *int      `json:"publish_type"`
	Detail      *Metrics  `json:"detail"`
	Totals      []Metrics `json:"detail_list"`
}

type AnalyticsResult struct {
	List  []AnalyticsRow  `json:"list"`
	Delay json.RawMessage `json:"is_delay"`
}

// The docs specify boolean, but the official examples use a JSON string.
func (r AnalyticsResult) Delayed() bool {
	return string(r.Delay) == "true" || string(r.Delay) == `"true"`
}

func (c *Client) Analytics(ctx context.Context, token, method, begin, end string) (AnalyticsResult, error) {
	var r AnalyticsResult
	err := c.PostJSON(ctx, "/datacube/"+method, url.Values{"access_token": {token}}, map[string]string{"begin_date": begin, "end_date": end}, &r)
	if err == nil && r.List == nil {
		err = errors.New("微信统计未返回列表")
	}
	return r, err
}
