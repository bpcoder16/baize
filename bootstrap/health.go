package bootstrap

import (
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/bpcoder16/baize/appconfig"
)

func printHealthTargets(out io.Writer, path string, plan Plan) error {
	if err := plan.validate(); err != nil {
		return err
	}
	cfg, loadErr := appconfig.Load(path)
	if loadErr != nil {
		return loadErr
	}
	var targets strings.Builder
	owners := make(map[string]string)
	for _, service := range plan.enabledServices(cfg.DisabledServices) {
		if service.HealthAddr == nil {
			continue
		}
		addr, err := service.HealthAddr(cfg.Env.ConfigDirPath)
		if err != nil {
			return fmt.Errorf("health target %s: %w", service.Name, err)
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return fmt.Errorf("health target %s: %w", service.Name, err)
		}
		n, err := net.LookupPort("tcp", port)
		if err != nil || n == 0 {
			return fmt.Errorf("health target %s: %q requires a fixed TCP port", service.Name, addr)
		}
		// 通配监听从对应地址族的回环接口探测，明确绑定的地址原样使用。
		if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
			if host == "" || ip.To4() != nil {
				host = "127.0.0.1"
			} else {
				host = "::1"
			}
		}
		endpoint := net.JoinHostPort(host, strconv.Itoa(n))
		// 两个服务若解析到同一目标，一次 HTTP 200 无法证明各自都已启动。
		if other, exists := owners[endpoint]; exists {
			return fmt.Errorf("health targets %s and %s use the same endpoint %s", other, service.Name, endpoint)
		}
		owners[endpoint] = service.Name
		target := url.URL{Scheme: "http", Host: endpoint, Path: "/health"}
		_, _ = fmt.Fprintf(&targets, "%s\t%s\n", service.Name, target.String())
	}
	if targets.Len() == 0 {
		return fmt.Errorf("no enabled services with health targets in %s", path)
	}
	// 全部验证成功后才输出，调用方不会取得部分清单。
	_, writeErr := io.WriteString(out, targets.String())
	return writeErr
}
