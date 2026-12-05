// Package namepart 统一入口配置、启动清单和脚手架共用的名称片段规则。
package namepart

import "regexp"

var pattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// Valid 仅接受非空的 ASCII 字母、数字、下划线和连字符组合。
func Valid(name string) bool { return pattern.MatchString(name) }
