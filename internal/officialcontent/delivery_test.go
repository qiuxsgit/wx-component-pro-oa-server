package officialcontent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/pkg/wxopen"
)

func TestMassBatchesAndRecovery(t *testing.T) {
	for n, want := range map[int][]int{1: nil, 2: {2}, 10000: {10000}, 10001: {9999, 2}, 20001: {10000, 9999, 2}, 25800: {10000, 10000, 5800}} {
		parts := splitMass(n)
		if len(parts) != len(want) {
			t.Fatalf("%d: %#v", n, parts)
		}
		for i, b := range parts {
			if b.Planned != want[i] || b.Index != i+1 {
				t.Fatal(parts)
			}
		}
	}
	j := PublishJob{Status: "submitting", Delivery: Delivery{Mode: "mass", Batches: splitMass(25800)}}
	j.private.Audience.OpenIDs = []string{"subscriber-do-not-return"}
	j.Batches[0].MsgID = "100"
	j.Batches[0].Status = "processing"
	data, _ := json.Marshal(j)
	if strings.Contains(string(data), "subscriber-do-not-return") {
		t.Fatal("disclosed recipients")
	}
	raw, _ := marshalTask(&j)
	if !strings.Contains(string(raw), "subscriber-do-not-return") {
		t.Fatal("missing durable snapshot")
	}
	result, err := parseMassEvent([]byte(`<xml><MsgID>100</MsgID><Status>send success</Status><TotalCount>10000</TotalCount><FilterCount>9876</FilterCount><SentCount>9800</SentCount><ErrorCount>76</ErrorCount></xml>`))
	if err != nil {
		t.Fatal(err)
	}
	j.MessageDataID = "546"
	if !j.massResult(result) || j.Status != "pending" || *j.Batches[0].SentCount != 9800 {
		t.Fatalf("%+v", j)
	}
	if j.massResult(result) {
		t.Fatal("duplicate callback advanced twice")
	}
	j.Batches[1].MsgID = "101"
	j.Batches[1].Status = "processing"
	if !j.massResult(massResult{ID: "101", Status: "SEND_FAIL"}) || j.Status != "partial" {
		t.Fatal(j)
	}
}

func TestSubmissionFailures(t *testing.T) {
	j := PublishJob{Status: "submitting"}
	j.reject(&wxopen.APIError{ErrCode: -1})
	if j.Status != "pending" || time.Until(*j.private.NextAt) > time.Minute {
		t.Fatal(j)
	}
	j.reject(&wxopen.APIError{ErrCode: 45011})
	if j.Status != "pending" {
		t.Fatal("per-minute limit must be retried")
	}
	j.reject(&wxopen.APIError{ErrCode: -1})
	j.reject(&wxopen.APIError{ErrCode: -1})
	if j.Status != "paused" {
		t.Fatal(j)
	}
	for _, code := range []int{45009, 45028} {
		quota := PublishJob{}
		quota.reject(&wxopen.APIError{ErrCode: code})
		if quota.Status != "paused" {
			t.Fatal("quota must pause", code)
		}
	}
	j.reject(nil)
	if j.Status != "unknown" || !j.activeSlot() {
		t.Fatal("uncertain outcome must retain slot")
	}
}

func TestScheduledVersion(t *testing.T) {
	d := PlatformDraft{Revision: "3", PushedRevision: "2", WechatState: "pushed", WechatMediaID: "m"}
	if validateLink(d, "m", "") == nil || validateLink(d, "m", "2") == nil || validateLink(d, "m", "3") != nil {
		t.Fatal("expected explicit current platform confirmation")
	}
	if validateLink(d, "old", "3") == nil {
		t.Fatal("historical media ID")
	}
}
