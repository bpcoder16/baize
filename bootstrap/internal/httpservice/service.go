// Package httpservice 将 Pixiu HTTP 服务器接入白泽的服务生命周期。
package httpservice

import (
	"errors"

	"github.com/bpcoder16/pixiu/infra/apprun"
	"github.com/bpcoder16/pixiu/infra/httpserver"
)

// Service 适用于只需停收和排空 HTTP 请求的服务。
func Service(name string, server *httpserver.Server) apprun.Service {
	return apprun.Service{
		Name: name,
		Run: func() error {
			// 其他服务启动失败时，统一停收可能先于本服务开始监听。
			err := server.Run()
			if errors.Is(err, httpserver.ErrClosed) {
				return nil
			}
			return err
		},
		Stop:   server.Stop,
		Wait:   server.Wait,
		Cancel: server.Cancel,
	}
}
