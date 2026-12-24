package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	oa "gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/officialcontent"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

func TestUniqueTextChange(t *testing.T) {
	before := `<p>正文<strong>重点</strong></p><img data-draft-asset="42"><p>正文</p>`
	if _, err := oa.ReplaceArticleText(before, "正文", "哎"); err == nil {
		t.Fatal("non-unique text")
	}
	if _, err := oa.ReplaceArticleText(before, "42", "7"); err == nil {
		t.Fatal("attribute")
	}
	got, err := oa.ReplaceArticleText(before, "重点", "<新>")
	if err != nil || !strings.Contains(got, `<strong>&lt;新&gt;</strong>`) || !strings.Contains(got, `data-draft-asset="42"`) {
		t.Fatal(got, err)
	}
}

func TestMarkdownAndRecheckBeforeArticleSave(t *testing.T) {
	checked := false
	scope := oa.Scope{Recheck: func(context.Context) error { checked = true; return provider.ErrForbidden }}
	args := draftArgs{Article: oa.PlatformArticleInput{"markdown": json.RawMessage(`"## 介绍\n\n**内容**"`)}}
	_, err := args.write(t.Context(), nil, scope, "create_platform_draft")
	var body string
	if err != provider.ErrForbidden || !checked || json.Unmarshal(args.Article["content"], &body) != nil || !strings.Contains(body, "<strong>内容</strong>") || args.Article["markdown"] != nil {
		t.Fatal(err, body)
	}
	checked = false
	args.Article["markdown"] = json.RawMessage(`"冲突"`)
	if _, err = args.write(t.Context(), nil, scope, "create_platform_draft"); err == nil || checked {
		t.Fatal("ambiguous article data accepted")
	}
}
