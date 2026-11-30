//go:build !with_openapi

package httpboot

import (
	"github.com/bpcoder16/pixiu/infra/ginx"
	"github.com/gin-gonic/gin"
)

func registerOpenAPI(*gin.RouterGroup, []ginx.OpenAPIModule) error {
	return nil
}
