package httpapi

import (
	"errors"
	"net/http"
	"regexp"

	"github.com/gin-gonic/gin"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/openkey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/provider"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/weboauth"
)

var authState = regexp.MustCompile(`^[a-f0-9]{64}$`)

func RegisterOAuth(r *gin.Engine, oauth *weboauth.Service, keys *openkey.Service) {
	g := r.Group("/oauth", noStore)
	g.POST("/authorize", func(c *gin.Context) {
		var in weboauth.AuthorizeInput
		key, ok := signedObject(c, keys, &in, "state", "code_challenge", "code_challenge_method")
		if !ok {
			return
		}
		result, err := oauth.Authorize(c.Request.Context(), key, in)
		if err != nil {
			openError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
	})
	g.GET("/authorize", func(c *gin.Context) {
		q := c.Request.URL.Query()
		if len(q) != 1 || len(q["ticket"]) != 1 {
			c.String(http.StatusBadRequest, "授权链接无效，请从原入口重新发起。")
			return
		}
		result, err := oauth.Start(c.Request.Context(), q.Get("ticket"), c.Request.Host)
		if err != nil {
			if errors.Is(err, weboauth.ErrGrant) || errors.Is(err, provider.ErrForbidden) || errors.Is(err, openkey.ErrClient) {
				c.String(http.StatusBadRequest, "授权链接已失效，请从原入口重新发起。")
			} else {
				c.String(http.StatusServiceUnavailable, "暂时无法发起授权，请稍后从原入口重试。")
			}
			return
		}
		http.SetCookie(c.Writer, bindingCookie(result.State, result.Browser, 600))
		c.Redirect(http.StatusFound, result.URL)
	})
	g.POST("/wechat/complete", func(c *gin.Context) {
		origin, err := oauth.AuthOrigin(c.Request.Context())
		if err != nil {
			openError(c, err)
			return
		}
		if c.GetHeader("Origin") != origin || "https://"+c.Request.Host != origin {
			openError(c, weboauth.ErrRequest)
			return
		}
		var in weboauth.CompleteInput
		if !ReadObject(c, &in, "state", "code", "appid") {
			return
		}
		if !authState.MatchString(in.State) {
			openError(c, weboauth.ErrRequest)
			return
		}
		cookie, err := c.Request.Cookie(bindingCookie(in.State, "", 0).Name)
		if err != nil {
			openError(c, weboauth.ErrRequest)
			return
		}
		redirect, err := oauth.Complete(c.Request.Context(), in, cookie.Value)
		if err != nil {
			if errors.Is(err, weboauth.ErrGrant) {
				err = weboauth.ErrRequest
			}
			openError(c, err)
			return
		}
		http.SetCookie(c.Writer, bindingCookie(in.State, "", -1))
		c.JSON(http.StatusOK, gin.H{"redirect_url": redirect})
	})
	g.POST("/exchange", func(c *gin.Context) {
		var in struct {
			Code     string `json:"code"`
			Verifier string `json:"code_verifier"`
		}
		key, ok := signedObject(c, keys, &in, "code", "code_verifier")
		if !ok {
			return
		}
		id, err := oauth.Exchange(c.Request.Context(), key, in.Code, in.Verifier)
		if err != nil {
			openError(c, err)
			return
		}
		c.JSON(http.StatusOK, id)
	})
}

func bindingCookie(state, value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: "__Host-wxcp_oa_" + state, Value: value, Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: maxAge}
}

func noStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Next()
}

func signedObject(c *gin.Context, keys *openkey.Service, dst any, fields ...string) (openkey.Key, bool) {
	body, err := jsonBody(c)
	if err != nil || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery || openkey.DecodeObject(body, dst, fields...) != nil {
		openError(c, weboauth.ErrRequest)
		return openkey.Key{}, false
	}
	key, err := keys.Authenticate(c.Request, body)
	if err != nil {
		openError(c, err)
		return openkey.Key{}, false
	}
	return key, true
}

func openError(c *gin.Context, err error) {
	code, value := http.StatusServiceUnavailable, "temporarily_unavailable"
	switch {
	case errors.Is(err, openkey.ErrClient):
		code, value = http.StatusUnauthorized, "invalid_client"
	case errors.Is(err, provider.ErrForbidden):
		code, value = http.StatusForbidden, "access_denied"
	case errors.Is(err, weboauth.ErrRequest):
		code, value = http.StatusBadRequest, "invalid_request"
	case errors.Is(err, weboauth.ErrGrant):
		code, value = http.StatusBadRequest, "invalid_grant"
	}
	c.JSON(code, gin.H{"error": value})
}
