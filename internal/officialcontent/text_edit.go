package officialcontent

import (
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// ReplaceArticleText restricts a local edit to one unambiguous text node.
// Attributes, cards and spans spanning multiple nodes are never replaced.
func ReplaceArticleText(body, quote, replacement string) (string, error) {
	root := parsePlatformHTML(body)
	matched, err := uniqueArticleText(root, quote)
	if err != nil {
		return "", err
	}
	matched.Data = strings.Replace(matched.Data, quote, replacement, 1)
	return renderPlatformHTML(root), nil
}

// InsertArticleImage inserts a separate block after a unique quote's top-level block.
// Leaving the quote empty appends the image at the end.
func InsertArticleImage(body, quote, assetID string) (string, error) {
	id, err := strconv.ParseInt(assetID, 10, 64)
	if err != nil || id <= 0 {
		return "", InputError("请选择有效的正文图片")
	}
	root := parsePlatformHTML(body)
	var before *html.Node
	if quote != "" {
		matched, err := uniqueArticleText(root, quote)
		if err != nil {
			return "", err
		}
		for matched.Parent != root {
			matched = matched.Parent
		}
		before = matched.NextSibling
	}
	p := &html.Node{Type: html.ElementNode, Data: "p"}
	p.AppendChild(&html.Node{Type: html.ElementNode, Data: "img", Attr: []html.Attribute{{Key: "data-draft-asset", Val: assetID}}})
	root.InsertBefore(p, before)
	return renderPlatformHTML(root), nil
}

func uniqueArticleText(root *html.Node, quote string) (*html.Node, error) {
	var matched *html.Node
	count := 0
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if isCard(n) {
			return
		}
		if n.Type == html.TextNode {
			if j := strings.Index(n.Data, quote); j >= 0 {
				matched = n
				count++
				if strings.Contains(n.Data[j+1:], quote) {
					count++
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	if quote != "" {
		visit(root)
	}
	if count != 1 {
		return nil, InputError("原文定位不唯一、跨格式或涉及卡片，请重新读取目标篇目")
	}
	return matched, nil
}
