// Command baize 创建基于白泽的 Go 服务工程。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"

	"github.com/bpcoder16/baize/cmd/baize/internal/scaffold"
)

const usage = `Baize 服务脚手架

用法
  baize new [选项] <项目名>   创建 Go 项目，按选项接入资源和服务
  baize version             显示当前 CLI 版本
  baize help                显示此帮助

示例
  baize new order-service
  baize new --service http --service pprof --service prometheus api-service
  baize new --resource mysql:orders --service http --service cron order-service

运行 baize new --help 查看完整选项和支持的资源、服务类型。`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func buildVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

func run(ctx context.Context, args []string, out, diagnostics io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(diagnostics, usage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		_, _ = fmt.Fprintln(out, usage)
		return 0
	case "version":
		if len(args) != 1 {
			_, _ = fmt.Fprintln(diagnostics, usage)
			return 2
		}
		_, _ = fmt.Fprintln(out, "baize", buildVersion())
		return 0
	case "new":
		var opts scaffold.Options
		f := flag.NewFlagSet("new", flag.ContinueOnError)
		f.SetOutput(diagnostics)
		f.Usage = func() {
			_, _ = fmt.Fprintln(diagnostics, "用法: baize new [选项] 项目名\n项目名同时用作 Go 模块名。生成项目使用与当前 CLI 相同的 Baize 版本。\n资源和服务按显式选项生成。省略这两类选项时只生成基础骨架。")
			f.PrintDefaults()
		}
		f.Func(
			"resource",
			"可重复，类型[:实例]，默认实例名 default。可选 "+scaffold.ResourceChoices(),
			func(v string) error {
				opts.Resources = append(opts.Resources, v)
				return nil
			},
		)
		f.Func(
			"service",
			"可重复。按传入值登记服务。可选 "+scaffold.ServiceChoices(),
			func(v string) error {
				opts.Services = append(opts.Services, v)
				return nil
			},
		)
		if err := f.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if f.NArg() != 1 {
			f.Usage()
			return 2
		}
		opts.Name = f.Arg(0)
		if err := scaffold.Create(ctx, ".", buildVersion(), opts); err != nil {
			_, _ = fmt.Fprintln(diagnostics, err)
			return 1
		}
		_, _ = fmt.Fprintf(out, "已创建 %s，启动命令见 %s/README.md\n", opts.Name, opts.Name)
		return 0
	default:
		_, _ = fmt.Fprintln(diagnostics, usage)
		return 2
	}
}
