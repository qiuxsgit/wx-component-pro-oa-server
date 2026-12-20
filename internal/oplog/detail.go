package oplog

import "github.com/gin-gonic/gin"

func SetDetail(c *gin.Context, detail map[string]any) { c.Set("oa.detail", detail) }
