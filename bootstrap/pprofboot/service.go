// Package pprofboot 装配独立的回环诊断服务。
package pprofboot

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"time"

	"github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/constant"
	"github.com/bpcoder16/pixiu/infra/apprun"
	"github.com/bpcoder16/pixiu/infra/configx"
	"github.com/bpcoder16/pixiu/infra/httpserver"
	"github.com/bpcoder16/pixiu/infra/pprofx"
)

// config 对应 pprof.yaml。默认开放的端点用指针区分省略和显式关闭。
type config struct {
	// Addr 指定诊断服务的监听地址，默认 127.0.0.1:6060，仅允许回环 IP 和非零端口。
	Addr string `mapstructure:"addr"`
	// CPU 控制 profile 端点，默认开放。按请求采样 1～30 秒，默认 30 秒，另预留 3 秒写入。
	CPU *bool `mapstructure:"cpu"`
	// Heap 控制存活堆对象快照端点，默认开放。关闭端点不改变内存采样率。
	Heap *bool `mapstructure:"heap"`
	// Allocs 控制累计内存分配快照端点，默认开放。关闭端点不改变内存采样率。
	Allocs *bool `mapstructure:"allocs"`
	// Goroutine 控制协程堆栈快照端点，默认开放。debug=2 会暂停业务协程，输出可能截断。
	Goroutine *bool `mapstructure:"goroutine"`
	// Trace 控制执行跟踪端点，默认开放。按请求跟踪 1～5 秒，默认 1 秒，另预留 1 秒写入。
	Trace *bool `mapstructure:"trace"`
	// Mutex 控制锁竞争采样和对应端点，默认关闭。启用后平均每 10 次锁竞争采样一次。
	Mutex bool `mapstructure:"mutex"`
	// Block 控制阻塞采样和对应端点，默认关闭。启用后按 1 毫秒阻塞时间持续采样。
	Block bool `mapstructure:"block"`
}

func readConfig(dir string) (string, pprofx.Config, error) {
	path := filepath.Join(dir, "pprof.yaml")
	cfg, err := configx.Parse[config](path)
	if err != nil {
		return "", pprofx.Config{}, err
	}
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:6060"
	}
	// 不解析主机名，避免校验和实际监听时解析出不同地址。
	addr, err := netip.ParseAddrPort(cfg.Addr)
	if err != nil || !addr.Addr().IsLoopback() || addr.Addr().Zone() != "" || addr.Port() == 0 {
		return "", pprofx.Config{}, fmt.Errorf("pprofboot: %q addr %q requires a loopback IP and a nonzero port", path, cfg.Addr)
	}
	return addr.String(), pprofx.Config{
		DisableCPU:       cfg.CPU != nil && !*cfg.CPU,
		DisableHeap:      cfg.Heap != nil && !*cfg.Heap,
		DisableAllocs:    cfg.Allocs != nil && !*cfg.Allocs,
		DisableGoroutine: cfg.Goroutine != nil && !*cfg.Goroutine,
		DisableTrace:     cfg.Trace != nil && !*cfg.Trace,
		EnableMutex:      cfg.Mutex,
		EnableBlock:      cfg.Block,
	}, nil
}

// Service 声明进程唯一的 pprof 服务，可单独运行，也可与其他常驻服务一起运行。
// Build 读取入口配置同目录的 pprof.yaml，Run 才开启所选采样并监听。
// 开启 mutex 或 block 时由本服务独占对应的进程采样设置。
func Service() bootstrap.Service {
	return bootstrap.Service{
		Name:  constant.ServicePprof,
		Build: build,
	}
}

func build(_ context.Context, dir string) (apprun.Service, error) {
	addr, cfg, err := readConfig(dir)
	if err != nil {
		return apprun.Service{}, err
	}
	server, err := httpserver.New(httpserver.Config{
		Addr: addr,
		// 服务统一以 45 秒兜底。pprofx 在请求的采集时长上为 CPU 和 Trace 分别预留 3 秒和 1 秒写入。
		WriteTimeout: 45 * time.Second,
	}, pprofx.NewWithConfig(cfg))
	if err != nil {
		return apprun.Service{}, err
	}
	return apprun.Service{
		Name: constant.ServicePprof,
		Run: func() error {
			stopSampling := cfg.StartSampling()
			defer stopSampling()
			runErr := server.Run()
			if errors.Is(runErr, httpserver.ErrClosed) {
				return nil
			}
			return runErr
		},
		Stop: func() error {
			// 仅调用 server.Stop() 会让在途采集继续，长时间的 CPU 采集可能耗尽各服务共享的停机时间。
			// 停机时可以中断诊断采集，因此使用 server.Cancel()，在停收后取消请求的 Context，
			// 让 CPU 和 Trace 提前结束采集。
			server.Cancel()
			return nil
		},
		Wait:   server.Wait,
		Cancel: server.Cancel,
	}, nil
}
