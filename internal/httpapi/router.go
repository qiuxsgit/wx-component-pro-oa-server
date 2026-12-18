// Package httpapi publishes the OA application's HTTP endpoints.
package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// New registers the readiness endpoint. Dependency errors are not exposed.
func New(check func(context.Context) error) *gin.Engine {
	r := gin.New()
	r.RedirectTrailingSlash = false
	r.GET("/health", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if err := check(ctx); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	return r
}
