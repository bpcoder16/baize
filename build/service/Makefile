# 复制到业务项目根目录后，优先设置 BINARY_NAME 和 OPENAPI_MODULES。
# GO 默认使用 PATH 中的 go，需要指定工具链时可在命令行传入 GO=/path/to/go。
GO ?= go

# 将 my-service 改为实际部署的程序名，例如 user-service。打包后位于 bin/ 下。
BINARY_NAME ?= my-service

# 单模块项目可沿用 v1。多个模块用空格分隔，例如 app web admin。
# 每个模块名都应对应 openapi/<模块名>.go 和 httpboot.Gin 中登记的名称。
OPENAPI_MODULES ?= v1

# 默认生成 Go 文档并扫描独立注释块。需要额外导出 JSON 和 YAML 时，取消下一行的注释。
# SWAG_FLAGS ?= --outputTypes go,json,yaml --parseFuncBody

# 以下规则自动定位并加载当前项目使用的 Baize 模板，通常可直接沿用。
BAIZE_TEMPLATE ?= $(shell "$(GO)" list -f '{{.Dir}}/build/service' github.com/bpcoder16/baize)
# GNU Make 会忽略 := 后的前导空格。empty 的值为空，两个 $(empty) 展开后只留下中间的一个空格。
# include 用 $(space) 将模板路径中的空格转义。业务项目可原样保留下面两行变量定义。
empty :=
space := $(empty) $(empty)
# include 加载 Baize 的 service.mk，提供 package、package-test 和 openapi 三个目标。业务项目可原样保留这一行。
include $(subst $(space),\$(space),$(BAIZE_TEMPLATE))/service.mk
