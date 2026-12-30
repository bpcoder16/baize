package bootstrap

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/bpcoder16/pixiu/lifecycle"
)

// RunCLI 解析 -c / --conf，接管 SIGINT、SIGTERM 并运行 plan。
// 正常退出或显示帮助返回 0，启动、运行或关闭失败返回 1，参数错误返回 2。
// 资源回收超时时，RunCLI 直接返回 1，不向 stderr 打印错误，以免阻塞进程退出。
// 建议在 main 中调用 os.Exit(bootstrap.RunCLI(plan))，确保进程按返回码立即退出。
func RunCLI(plan Plan) int {
	flags := flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	const defaultPath = "./conf/app.yaml"
	var path string
	listHealth := flags.Bool("health-targets", false, "列出已启用服务的本机 /health 地址后退出")
	flags.StringVar(&path, "conf", defaultPath, "应用配置文件路径")
	flags.StringVar(&path, "c", defaultPath, "--conf 的简写")
	if err := flags.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		_, _ = fmt.Fprintf(os.Stderr, "unexpected argument %q\n", flags.Arg(0))
		flags.Usage()
		return 2
	}
	if *listHealth {
		if err := printHealthTargets(os.Stdout, path, plan); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// 首次信号触发排空，同时恢复系统信号处理，允许再次中断。
	context.AfterFunc(ctx, stop)
	if err := Run(ctx, path, plan); err != nil {
		// 资源回收期限已耗尽，避免错误格式化或写入 stderr 阻塞进程退出。
		if errors.Is(err, lifecycle.ErrCloseTimeout) {
			return 1
		}
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
