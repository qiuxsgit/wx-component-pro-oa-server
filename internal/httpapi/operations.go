package httpapi

import (
	"context"
	"io"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/userapi"
	"github.com/gin-gonic/gin"
)

var projectRead = regexp.MustCompile(`^/projects(/[1-9][0-9]*/nodes(/[1-9][0-9]*)?)?$`)

// The provider rechecks the binding, membership and each business permission.
func operationAllowed(op provider.Operation) bool {
	base := "/tenants/" + op.TenantID
	if path.Clean(op.Path) != op.Path || strings.ContainsAny(op.Path, "?#%\\") {
		return false
	}
	if op.Method == http.MethodGet {
		if op.Path == base {
			return true
		}
		if rel, ok := strings.CutPrefix(op.Path, base); ok {
			switch rel {
			case "/authorizers", "/ai-credits/balance", "/ai-credits/ledger":
				return true
			}
			if projectRead.MatchString(rel) {
				return true
			}
		}
	}
	rel, ok := strings.CutPrefix(op.Path, base+"/authorizers/"+op.AppID)
	if !ok {
		return false
	}
	return userapi.MiniLinkRoute(op.Method, rel) || userapi.NotificationRoute(op.Method, rel) || op.Method == http.MethodGet && (rel == "" || rel == "/endpoint") ||
		strings.HasPrefix(rel, "/content/") || strings.HasPrefix(rel, "/menu/") ||
		rel == "/auto-reply" || rel == "/auto-reply/match"
}

func RegisterOperations(g *gin.RouterGroup, client *provider.Client, business http.Handler) {
	handle := func(c *gin.Context) {
		op := provider.Operation{
			TenantID: c.Param("tid"), AppID: c.Param("appid"), Binding: Operator(c).Binding,
			Session: c.GetString("oa.session"), Method: c.Request.Method, Path: c.Param("path"),
			Headers: make(map[string]string),
		}
		if op.Binding == "" || !operationAllowed(op) || op.Method != http.MethodGet && c.GetHeader("X-Workspace-Request") != "1" {
			c.JSON(http.StatusForbidden, gin.H{"error": "access_denied"})
			return
		}
		// Content, menus and replies run in the OA database. Only workspace
		// resources and the shared AI runtime need the provider after authorization.
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Minute)
		defer cancel()
		_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(10 * time.Minute))
		rel := strings.TrimPrefix(op.Path, "/tenants/"+op.TenantID+"/authorizers/"+op.AppID)
		if userapi.MiniLinkRoute(op.Method, rel) || userapi.NotificationRoute(op.Method, rel) || strings.HasPrefix(rel, "/content/") || strings.HasPrefix(rel, "/menu/") || strings.HasPrefix(rel, "/auto-reply") {
			operator := Operator(c)
			tid, _ := strconv.ParseInt(op.TenantID, 10, 64)
			uid, _ := strconv.ParseInt(operator.OperatorID, 10, 64)
			access := provider.Access{
				TenantID: tid, UserID: uid, AppID: op.AppID, Actor: operator.Actor, Binding: op.Binding,
				OpenAccount: operator.OpenAccount, Permissions: operator.Permissions, FuncIDs: operator.FuncIDs, AIAvailable: operator.AIAvailable,
				Client: client, Session: op.Session, ServiceAccount: operator.ServiceAccount, Verified: operator.Verified,
			}
			if rel != "/content/ai" && !strings.HasPrefix(rel, "/content/ai/questions/") {
				req := c.Request.Clone(provider.WithAccess(ctx, access))
				req.URL.Path = op.Path
				req.URL.RawPath = ""
				req.RequestURI = req.URL.RequestURI()
				business.ServeHTTP(c.Writer, req)
				return
			}
			if !authorizeWriting(c, access) {
				return
			}
			op.Path = "/tenants/" + op.TenantID + "/authorizers/" + op.AppID + "/ai" + strings.TrimPrefix(rel, "/content/ai")
		}
		if q := c.Request.URL.RawQuery; q != "" {
			op.Path += "?" + q
		}
		for _, h := range []string{"Accept", "Content-Type", "Range", "X-AI-Reasoning", "X-AI-Credits", "X-AI-Run-ID"} {
			if v := c.GetHeader(h); v != "" {
				op.Headers[h] = v
			}
		}
		var err error
		if op.Method != http.MethodGet {
			op.Body, err = io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 12<<20))
			if err != nil {
				c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "invalid_body"})
				return
			}
		}
		resp, err := client.Operate(ctx, op)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": "operation_unavailable"})
			return
		}
		defer resp.Body.Close() //nolint:errcheck // Read-only response.
		for _, h := range []string{"Cache-Control", "Content-Type", "Content-Range", "Accept-Ranges", "Content-Disposition", "Last-Modified"} {
			if v := resp.Header.Get(h); v != "" {
				c.Header(h, v)
			}
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Status(resp.StatusCode)
		var out io.Writer = c.Writer
		kind := resp.Header.Get("Content-Type")
		if strings.HasPrefix(kind, "text/event-stream") || strings.HasPrefix(kind, "application/x-ndjson") {
			c.Header("X-Accel-Buffering", "no")
			out = eventWriter{c.Writer}
		}
		if _, err := io.Copy(out, resp.Body); err != nil {
			c.Abort()
		}
	}
	for _, method := range []string{"GET", "POST", "PATCH", "PUT", "DELETE"} {
		g.Handle(method, "/operations/*path", handle)
	}
}

type eventWriter struct{ w gin.ResponseWriter }

func (s eventWriter) Write(p []byte) (int, error) {
	n, err := s.w.Write(p)
	s.w.Flush()
	return n, err
}
