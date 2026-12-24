// Package prometheusboot 在独立端口提供本进程的 Prometheus 指标。
// 在 Plan.Services 中声明一次 Service()，将 prometheus.yaml 放在 app.yaml 同目录。
// 默认只监听 127.0.0.1:18881。跨主机抓取时应配置内网监听地址并限制访问来源。
//
// # 业务指标
//
// 在 Plan.Prepare 或服务 Build 中通过 FromContext 借用本次启动的注册表。
// 启动时注册一次，将指标对象交给业务使用。下面的函数需要导入 context、
// github.com/prometheus/client_golang/prometheus 和本包。
//
//	func registerJobs(ctx context.Context, jobs prometheus.Counter) error {
//		reg, ok := prometheusboot.FromContext(ctx)
//		if !ok {
//			return nil
//		}
//		return reg.Register(jobs)
//	}
//
// 在请求或任务执行时直接调用 jobs.Inc()。默认注册表中的采集器不会自动导出。
//
// # 命名和采集约束
//
// 业务使用自己的前缀，例如 orders_jobs_completed_total。go_、process_ 和 baize_
// 保留给运行时、进程和框架，包括直方图派生的 _bucket、_sum、_count。
// 注册成功不能排除派生名冲突，首次出现相关样本后可能导致整个抓取返回 500。
// 标签使用有限的取值集合，避免订单号、用户 ID 和原始请求路径。
//
// 自定义采集器须支持并发，Describe 提供完整描述符，采集及取值回调避免 panic。
// Collect 只读取内存计数或快照。涉及数据库、Redis 或远程请求的统计应在后台
// 定期更新 Gauge。请求取消无法中止正在执行的 Collect，返回前仍占用抓取名额。
// 批量采集及错误处理遵循 Pixiu prometheusx 的采集约束。
package prometheusboot
