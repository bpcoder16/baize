// Package bootstrap 按宿主提供的入口配置装配环境、日志、共享资源、业务准备和常驻服务。
//
// 每个进程通过 Run 或 RunCLI 启动一次。env.Init 成功后，即使后续装配失败，
// 回收资源也不会重置进程环境、time.Local 或日志注册表。需要重新启动时请使用新进程。
// 命名客户端由本次 Plan 统一打开和关闭，宿主仅在资源就绪至回收前借用。
package bootstrap
