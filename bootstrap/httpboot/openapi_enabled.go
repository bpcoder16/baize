//go:build with_openapi

package httpboot

import (
	"github.com/bpcoder16/pixiu/infra/ginx"
	"github.com/gin-gonic/gin"
)

func registerOpenAPI(group *gin.RouterGroup, modules []ginx.OpenAPIModule) error {
	return ginx.RegisterOpenAPI(group, modules...)
}
