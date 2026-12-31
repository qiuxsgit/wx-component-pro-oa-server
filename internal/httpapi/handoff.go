package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"golang.org/x/net/publicsuffix"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/openkey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
)

const oaCookie = "__Host-wxcp_oa_session"
const pendingPrefix = "__Host-wxcp_oa_start_"

type Origins struct{ Console, OA string }

func NewOrigins(console, oa string) (Origins, error) {
	site := func(origin string) string {
		host := strings.TrimPrefix(origin, "https://")
		if openkey.Origin(origin, true) != origin || strings.Contains(host, ":") {
			return ""
		}
		name, err := publicsuffix.EffectiveTLDPlusOne(host)
		if err != nil {
			return ""
		}
		return name
	}
	if console == oa || site(console) == "" || site(console) != site(oa) {
		return Origins{}, errors.New("两个工作台须使用同站不同主机的 HTTPS 地址")
	}
	return Origins{Console: console, OA: oa}, nil
}

type ConsoleProvider interface {
	Sessions
	Site(context.Context) (provider.Site, error)
	ConsoleOrigins(context.Context) (provider.Origins, error)
	Redeem(context.Context, provider.Handoff) (provider.Reference, error)
}

func RegisterConsole(r *gin.Engine, p ConsoleProvider, register ...func(*gin.RouterGroup)) *gin.RouterGroup {
	console := r.Group("/api/oa/v1", noStore, func(c *gin.Context) {
		current, err := p.ConsoleOrigins(c.Request.Context())
		if err != nil {
			c.AbortWithStatusJSON(503, gin.H{"error": "temporarily_unavailable"})
			return
		}

		origins, err := NewOrigins(current.Console, current.OA)
		if err != nil || current.Auth == current.OA || current.Auth == current.Console {
			c.AbortWithStatusJSON(503, gin.H{"error": "invalid_console_settings"})
			return
		}
		if "https://"+c.Request.Host != current.OA {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Set("oa.origins", origins)
		c.Next()
	})
	console.GET("/site", func(c *gin.Context) {
		site, err := p.Site(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
			return
		}
		c.JSON(http.StatusOK, site)
	})
	group := console.Group("/handoff")
	group.GET("/start", func(c *gin.Context) { c.MustGet("oa.origins").(Origins).start(c) })
	group.POST("/complete", func(c *gin.Context) { c.MustGet("oa.origins").(Origins).complete(c, p) })
	group.GET("/console", func(c *gin.Context) {
		origin := c.MustGet("oa.origins").(Origins).Console
		tid, app := c.Query("tid"), c.Query("appid")
		if validTarget(tid, app, "workspace") {
			origin += "/tenants/" + tid + "/workbench"
		} else if validTarget(tid, app, "overview") {
			origin += "/tenants/" + tid
			switch c.Query("page") {
			case "notifications":
				origin += "/notifications"
			case "tokens":
				origin += "/settings/profile?tab=tokens"
			case "profile":
				origin += "/settings/profile"
			case "logout":
				origin += "/workbench?logout=1"
			case "dispatch":
				origin += "/authorizers/" + app + "/dispatch"
			default:
				origin += "/authorizers/" + app
			}
		}
		c.Redirect(http.StatusFound, origin)
	})
	return operatorRoutes(console, p, register...)
}

func randomHex() string { var buf [32]byte; rand.Read(buf[:]); return hex.EncodeToString(buf[:]) }

func validTarget(tid, app, page string) bool {
	switch page {
	case "workspace", "workspace/topics", "workspace/calendar":
		return positiveID(tid) && app == ""
	case "overview", "docs", "access-keys", "menu", "mini-links", "auto-reply", "subscription-notices", "template-messages", "editor", "fans", "analytics",
		"content/drafts", "content/wechat-drafts", "content/materials", "content/records", "content/settings":
		return positiveID(tid) && appIDPattern.MatchString(app)
	}
	return false
}

func positiveID(raw string) bool {
	id, err := strconv.ParseInt(raw, 10, 64)
	return err == nil && id > 0 && strconv.FormatInt(id, 10) == raw
}

var mediaIDPattern = regexp.MustCompile("^[a-zA-Z0-9_-]{1,256}$")

// Only preserve the publication or draft. No arbitrary redirect parameters.
func operationQuery(page, raw string) (string, bool) {
	if raw == "" {
		return "", true
	}
	q, err := url.ParseQuery(strings.TrimPrefix(raw, "?"))
	if err != nil || !strings.HasPrefix(raw, "?") {
		return "", false
	}
	for _, values := range q {
		if len(values) != 1 {
			return "", false
		}
	}
	switch page {
	case "content/records":
		if len(q) == 1 && positiveID(q.Get("job")) {
			return "&" + q.Encode(), true
		}
	case "editor":
		if len(q) == 3 && positiveID(q.Get("draft_id")) && positiveID(q.Get("mcp_revision")) && len(q.Get("mcp_push")) <= 128 && mediaIDPattern.MatchString(q.Get("mcp_push")) {
			return "&" + q.Encode(), true
		}
		if len(q) == 1 && (positiveID(q.Get("draft_id")) || mediaIDPattern.MatchString(q.Get("media_id"))) {
			return "&" + q.Encode(), true
		}
	}
	return "", false
}

func setHostCookie(c *gin.Context, name, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{Name: name, Value: value, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, Path: "/", MaxAge: maxAge})
}

func (o Origins) start(c *gin.Context) {
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	tid, app, page := q.Get("tid"), q.Get("appid"), q.Get("page")
	fields := 2
	if app != "" {
		fields++
	}
	if err != nil || len(q) != fields || len(q["tid"]) != 1 || len(q["appid"]) > 1 || len(q["page"]) != 1 || !validTarget(tid, app, page) {
		c.String(400, "公众号工作台链接无效，请从控制台重新进入。")
		return
	}
	pending := 0
	for _, cookie := range c.Request.Cookies() {
		if strings.HasPrefix(cookie.Name, pendingPrefix) {
			pending++
		}
	}
	if pending >= 8 {
		c.String(429, "同时打开的登录页面过多，请完成登录后重试。")
		return
	}
	state, verifier := randomHex(), randomHex()
	challenge := sha256.Sum256([]byte(verifier))
	// Each tab gets its own browser proof. The provider binds the page and account to this challenge.
	setHostCookie(c, pendingPrefix+state, strings.Join([]string{verifier, tid, app, page}, "."), 600)
	q.Set("state", state)
	q.Set("challenge", hex.EncodeToString(challenge[:]))
	c.Redirect(http.StatusSeeOther, o.Console+"/oa-entry?"+q.Encode())
}

func (o Origins) complete(c *gin.Context, p ConsoleProvider) {
	if c.GetHeader("Origin") != o.Console {
		c.String(403, "请从控制台进入公众号工作台。")
		return
	}
	req := c.Request
	req.Body = http.MaxBytesReader(c.Writer, req.Body, 1024)
	if req.URL.RawQuery != "" || req.URL.ForceQuery || c.ContentType() != "application/x-www-form-urlencoded" || req.ParseForm() != nil || len(req.PostForm) != 2+len(req.PostForm["query"]) || len(req.PostForm["query"]) > 1 || len(req.PostForm["code"]) != 1 || len(req.PostForm["state"]) != 1 {
		c.String(400, "无效的登录请求。")
		return
	}
	state, code := req.PostForm.Get("state"), req.PostForm.Get("code")
	if !authState.MatchString(state) || !authState.MatchString(code) {
		c.String(400, "无效的登录请求。")
		return
	}
	name := pendingPrefix + state
	cookie, err := req.Cookie(name)
	if err != nil {
		c.String(400, "登录已超时或浏览器禁用了 Cookie，请从控制台重新进入。")
		return
	}
	setHostCookie(c, name, "", -1)
	parts := strings.Split(cookie.Value, ".")
	if len(parts) != 4 || !authState.MatchString(parts[0]) || !validTarget(parts[1], parts[2], parts[3]) {
		c.String(400, "登录信息无效，请从控制台重新进入。")
		return
	}
	in := provider.Handoff{TenantID: parts[1], AppID: parts[2], Page: parts[3], State: state, Verifier: parts[0], Code: code}
	query, ok := operationQuery(in.Page, req.PostForm.Get("query"))
	if !ok {
		c.String(400, "无效的公众号页面参数。")
		return
	}
	ref, err := p.Redeem(req.Context(), in)
	switch {
	case errors.Is(err, provider.ErrSession):
		c.String(401, "登录已失效，请返回控制台重新登录。")
		return
	case errors.Is(err, provider.ErrForbidden):
		c.String(403, "登录链接已失效或无权访问，请返回控制台核对账号。")
		return
	case err != nil || !authState.MatchString(ref.Session) || ref.MaxAge <= 0:
		c.String(503, "暂时无法登录，请稍后从控制台重试。")
		return
	}
	setHostCookie(c, oaCookie, ref.Session, ref.MaxAge)
	path := "/tenants/" + in.TenantID
	if in.AppID != "" {
		path += "/authorizers/" + in.AppID
	}
	if in.Page != "overview" {
		path += "/" + in.Page
	}
	c.Redirect(http.StatusSeeOther, path+"?oa_handoff=1"+query)
}
