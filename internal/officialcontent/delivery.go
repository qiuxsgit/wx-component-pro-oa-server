package officialcontent

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

type PublishInput struct {
	MediaID           string     `json:"media_id"`
	Revision          string     `json:"revision"`
	ConfirmedRevision string     `json:"confirmed_revision"`
	ScheduledAt       *time.Time `json:"scheduled_at"`
	Mode              string     `json:"mode"`
	AllowReprint      bool       `json:"allow_reprint"`
	Audience          Audience   `json:"audience"`
}

type Delivery struct {
	Mode           string     `json:"mode,omitempty"`
	ScheduledAt    *time.Time `json:"scheduled_at,omitempty"`
	ExecutedAt     *time.Time `json:"executed_at,omitempty"`
	OperatorName   string     `json:"operator_name,omitempty"`
	AudienceLabel  string     `json:"audience_label,omitempty"`
	AllowReprint   bool       `json:"allow_reprint"`
	Planned        int        `json:"planned,omitempty"`
	Batches        []Batch    `json:"batches,omitempty"`
	DeletedIndexes []int      `json:"deleted_indexes,omitempty"`
}

type Batch struct {
	Index   int    `json:"index"`
	MsgID   string `json:"msg_id,omitempty"`
	Planned int    `json:"planned"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Counts
}

type Counts struct {
	TotalCount  *int `json:"total_count,omitempty" xml:"TotalCount"`
	FilterCount *int `json:"filter_count,omitempty" xml:"FilterCount"`
	SentCount   *int `json:"sent_count,omitempty" xml:"SentCount"`
	ErrorCount  *int `json:"error_count,omitempty" xml:"ErrorCount"`
}

// Only the persistence envelope includes operator identity and pending recipients.
type taskData struct {
	Manual    bool               `json:",omitempty"`
	MCP       *provider.MCPGrant `json:",omitempty"`
	Sending   []string           `json:",omitempty"`
	Binding   string
	UserID    int64
	Audience  Audience
	NextAt    *time.Time
	Retries   int
	Cursor    int
	Confirmed string
}

type taskRecord struct {
	*PublishJob
	Task taskData `json:"_task"`
}

func marshalTask(j *PublishJob) ([]byte, error) {
	return json.Marshal(taskRecord{j, j.private})
}

func (j PublishJob) activeSlot() bool {
	switch j.Status {
	case "pending", "paused", "submitting", "processing":
		return true
	case "unknown":
		return j.ResolvedAt == nil
	}
	return false
}

func (j PublishJob) permission() string {
	if j.Mode == "mass" {
		return "oa.mass.send"
	}
	return "oa.publish"
}

func (j PublishJob) permits(ctx context.Context) bool {
	a := provider.Current(ctx)
	return (j.private.Binding == "" || j.private.Binding == a.Binding) && slices.Contains(a.Permissions, j.permission()) &&
		(!j.private.Audience.list() || slices.Contains(a.Permissions, "oa.fans.view"))
}

func (j PublishJob) RequiresFanAccess() bool { return j.private.Audience.list() }

func (a Audience) list() bool { return a.Kind == "filter" || a.Kind == "openids" }
func splitMass(n int) []Batch {
	var parts []Batch
	for n >= 2 {
		size := min(10000, n)
		if n-size == 1 {
			size--
		}
		parts = append(parts, Batch{Index: len(parts) + 1, Status: "pending", Planned: size})
		n -= size
	}
	return parts
}

func (j *PublishJob) currentBatch() *Batch {
	if j.private.Cursor >= len(j.Batches) {
		return nil
	}
	return &j.Batches[j.private.Cursor]
}

func (j *PublishJob) end(reason string) {
	j.Status = "failed"
	if j.private.Cursor > 0 {
		j.Status = "partial"
	}
	j.FailureReason = reason
	if b := j.currentBatch(); b != nil {
		b.Status = "failed"
		b.Reason = reason
	}
	j.private.NextAt = nil
	now := time.Now().UTC()
	j.ResultConfirmedAt = &now
}

func (j *PublishJob) pause(reason string) {
	j.Status = "paused"
	j.FailureReason = reason
	j.private.NextAt = nil
	if b := j.currentBatch(); b != nil {
		b.Status = "paused"
		b.Reason = reason
	}
}

func (j *PublishJob) reject(e *wxopen.APIError) {
	j.private.NextAt = nil
	if e == nil {
		j.Status = "unknown"
		j.FailureReason = "请求结果未知，请先核对微信任务，勿重复发送"
	} else {
		j.SubmitCode = e.ErrCode
		reason := fmt.Sprintf("微信未受理（%d）", e.ErrCode)
		switch e.ErrCode {
		case -1, 45011, 45061, 45066:
			delays := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}
			if j.private.Retries == len(delays) {
				j.pause(reason + "，重试次数已用完")
				return
			}
			next := time.Now().UTC().Add(delays[j.private.Retries])
			j.private.Retries++
			j.Status = "pending"
			j.FailureReason = reason + "，等待重试"
			j.private.NextAt = &next
		case 45009, 45028, 45029, 48001, 48004, 61007, 40001, 42001, 40014:
			j.pause(reason + "，请核对额度或账号授权")
		case 45065, 89504, 89505:
			j.Status = "unknown"
			j.FailureReason = "请核对已有任务及微信管理员确认状态"
		default:
			j.end(reason)
			return
		}
	}
	if b := j.currentBatch(); b != nil {
		b.Status = j.Status
		b.Reason = j.FailureReason
	}
}

type massResult struct {
	ID     string `xml:"MsgID"`
	Status string `xml:"Status"`
	Counts
	Items []struct {
		Index int    `xml:"ArticleIdx"`
		URL   string `xml:"ArticleUrl"`
	} `xml:"ArticleUrlResult>ResultList>item"`
}

func parseMassEvent(raw []byte) (massResult, error) {
	var m massResult
	err := xml.Unmarshal(raw, &m)
	if err == nil && (m.ID == "" || m.Status == "") {
		err = errors.New("群发通知缺少任务号或状态")
	}
	return m, err
}

func (j *PublishJob) massResult(m massResult) bool {
	idx := slices.IndexFunc(j.Batches, func(b Batch) bool { return b.MsgID == m.ID && m.ID != "" })
	if idx < 0 || m.Status == "SENDING" {
		return false
	}
	b := &j.Batches[idx]
	success := m.Status == "send success" || m.Status == "SEND_SUCCESS"
	if idx != j.private.Cursor || b.Status == "succeeded" || !j.activeSlot() {
		// A query may precede the callback containing counts and article links.
		if !success || b.Status != "succeeded" || m.TotalCount == nil || b.TotalCount != nil {
			return false
		}
	} else if !success {
		b.Counts = m.Counts
		j.end("微信群发未完成：" + m.Status)
		return true
	} else {
		b.Status = "succeeded"
		b.Reason = ""
		j.private.Cursor++
		j.private.Retries = 0
		now := time.Now().UTC()
		j.private.NextAt = nil
		j.FailureReason = ""
		if j.currentBatch() == nil {
			j.Status = "succeeded"
			j.ResultConfirmedAt = &now
		} else if j.MessageDataID == "" {
			j.pause("缺少可复用的微信图文数据 ID，请核对首批任务")
		} else {
			j.Status = "pending"
			j.private.NextAt = &now
		}
	}
	b.Counts = m.Counts
	for _, item := range m.Items {
		if item.Index > 0 && item.Index <= len(j.Articles) && item.URL != "" {
			j.Articles[item.Index-1]["article_url"], _ = json.Marshal(item.URL)
		}
	}
	return true
}

func validateLink(p PlatformDraft, media, confirmed string) error {
	if p.WechatMediaID != media || p.Locked || p.PushedRevision == "" || p.WechatState != "pushed" && p.WechatState != "publish_failed" {
		return ErrManagedDraft
	}
	if p.PushedRevision != p.Revision && confirmed != p.Revision {
		return InputError("平台稿有未推送的修改，请确认使用当前微信草稿")
	}
	return nil
}

func (j *PublishJob) massInput() (wxopen.MassInput, error) {
	a := j.private.Audience
	b := j.currentBatch()
	if b == nil {
		return wxopen.MassInput{}, ErrPublishRace
	}
	input := wxopen.MassInput{MediaID: j.MediaID, All: a.Kind == "all", TagID: a.TagID, AllowReprint: j.AllowReprint, ClientID: "oa" + strconv.FormatInt(j.ID, 36) + "-" + strconv.Itoa(b.Index)}
	if j.private.Cursor > 0 {
		if j.MessageDataID == "" {
			return input, InputError("微信未返回首批图文数据 ID")
		}
		input.MediaID = j.MessageDataID
	}
	if a.list() {
		if len(a.OpenIDs) < b.Planned || b.Planned < 2 {
			return input, InputError("有效接收人数不足，请核对名单")
		}
		input.OpenIDs = a.OpenIDs[:b.Planned]
	}
	return input, nil
}
