package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/jssdk"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/openkey"
	"gitee.com/qiuxsgit/wx-component-pro-oa-server/internal/weboauth"
)

func RegisterJSSDK(r *gin.Engine, service jssdk.Service, keys *openkey.Service) {
	r.POST("/jssdk/sign", noStore, func(c *gin.Context) {
		var in struct {
			URL string `json:"url"`
		}
		key, ok := signedObject(c, keys, &in, "url")
		if !ok {
			return
		}
		result, err := service.Sign(c.Request.Context(), key, in.URL)
		if err != nil {
			if errors.Is(err, jssdk.ErrURL) {
				err = weboauth.ErrRequest
			}
			openError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
	})
}
