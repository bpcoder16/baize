#!/usr/bin/env bash
set -euo pipefail

template=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
unset GOOS GOARCH
export GOWORK=off GOFLAGS=-tags=with_openapi
export OUTDIR="$work/output" TEST_OUTDIR="$work/output-test" OPENAPI_MODULES=v1

# 三个构建入口只能依赖 Make、Shell、Go 和系统工具。
mkdir "$work/no-python"
printf '#!/bin/sh\necho "unexpected Python invocation" >&2\nexit 127\n' > "$work/no-python/python3"
chmod +x "$work/no-python/python3"
ln -s python3 "$work/no-python/python"
export PATH="$work/no-python:$PATH"

run_make() {
    make -f Makefile BAIZE_TEMPLATE="$template" BINARY_NAME=example "$@"
}

# 宿主的 OpenAPI 前置规则在单独生成和打测试包时使用同一张 Make 依赖图。
cp "$template/Makefile" Makefile
cat >> Makefile <<'MAKE'
.PHONY: prepare-spec
openapi: prepare-spec
prepare-spec:
	@echo prepare-spec >> prepare.log
MAKE

printf 'module example.org/service\n' > go.mod
printf 'package main\nfunc main() {}\n' > main.go
mkdir openapi
printf '// @title V1\n// @version 1.0\npackage openapi\n' > openapi/v1.go

for name in Control SUPERVISE Deploy_Local_Node.sh SYNC_FILES.SH .Binary-Name; do
    if run_make check-output BINARY_NAME="$name"; then
        echo "accepted reserved binary name: $name" >&2
        exit 1
    fi
done

run_make check-release
[[ ! -e output && ! -e output-test && ! -e openapi/v1_docs.go ]]

# 单独编译只需要源码；并行执行时两个阶段必须各自使用正确的标签和输出目录。
run_make -j2 build-release build-test
grep -Fxq prepare-spec prepare.log
release_info=$(go version -m output/bin/example)
test_info=$(go version -m output-test/bin/example)
[[ "$release_info" != *'-tags=with_openapi'* && "$test_info" == *'-tags=with_openapi'* ]]
for info in "$release_info" "$test_info"; do
    [[ "$info" == *'GOOS=linux'* && "$info" == *'GOARCH=amd64'* && "$info" == *'CGO_ENABLED=0'* ]]
done
[[ -s openapi/v1_docs.go && ! -e output/conf.example && ! -e output-test/conf.example ]]

mkdir -p conf.example/nested/empty
printf 'env:\n  runMode: "debug"\n' > conf.example/app.yaml
printf 'template notes\n' > conf.example/nested/notes.txt
printf 'hidden template\n' > conf.example/.example
# 用新的输出目录，确保组包依赖会重新构建各自的程序。
run_make -j2 package package-test openapi OUTDIR="$work/release" TEST_OUTDIR="$work/test"
[[ "$(wc -l < prepare.log)" -eq 2 ]]
cmp output/bin/example release/bin/example
cmp output-test/bin/example test/bin/example
for out in release test; do
    diff -r conf.example "$out/conf.example"
    [[ ! -e "$out/deploy/openresty" && ! -e "$out/deploy/monitoring" ]]
    [[ -x "$out/bin/control" && -x "$out/bin/supervise" && -d "$out/status/example" ]]
    cmp "$template/supervise" "$out/bin/supervise"
    [[ -x "$out/bin/deploy_local_node.sh" ]]
    cmp "$template/deploy_local_node.sh" "$out/bin/deploy_local_node.sh"
    [[ -x "$out/bin/sync_files.sh" ]]
    cmp "$template/sync_files.sh" "$out/bin/sync_files.sh"
    "$out/bin/sync_files.sh" --help >/dev/null 2>&1
    grep -Fxq example "$out/bin/.binary-name"
done

# 只交付宿主维护的网关和监控目录，保留自定义文件、隐藏文件和空目录。
mkdir -p deploy/openresty/lua/lib/order-service deploy/openresty/conf.d/baize/order-service/empty
printf '# Gateway\n' > deploy/openresty/README.md
printf 'server { server_name custom.example.invalid; }\n' > deploy/openresty/conf.d/10-order-service.conf
printf 'local check = require "qilin.baize_ready"\ncheck("custom_http", "order-service", 200)\n' > deploy/openresty/lua/lib/order-service/healthcheck.lua
printf 'upstream custom_http { server 127.0.0.1:8880; keepalive 32; }\n' > deploy/openresty/conf.d/baize/order-service/upstream.conf
printf 'location /v1/ { proxy_pass http://custom_http; }\n' > deploy/openresty/conf.d/baize/order-service/location.conf
targets=deploy/monitoring/config/prometheus/scrape.d/targets/baize
mkdir -p "$targets"
printf '# Monitoring\n' > deploy/monitoring/README.md
printf '%s\n' '- targets: ["10.0.0.11:18881"]' > "$targets/order-service.prod.yaml"
printf '%s\n' '- targets: ["10.0.0.12:18881"]' > "$targets/order-service.test.yaml"
touch deploy/openresty/.example deploy/monitoring/.example deploy/unrelated.txt
run_make -j2 package package-test
for out in output output-test; do
    diff -r deploy/openresty "$out/deploy/openresty"
    diff -r deploy/monitoring "$out/deploy/monitoring"
    [[ ! -e "$out/deploy/unrelated.txt" ]]
done

# 构建类型不决定监控环境。复用输出目录时拒绝混入已下线的目标，也不要删除旧文件。
mv "$targets/order-service.test.yaml" retired.test.yaml
for goal in package package-test; do
    if run_make "$goal" BINARY_NAME=stale-build >stale.log 2>&1; then
        echo "accepted retired monitoring targets: $goal" >&2
        exit 1
    fi
    grep -Fq 'order-service.test.yaml' stale.log
done
for out in output output-test; do
    cmp retired.test.yaml "$out/$targets/order-service.test.yaml"
    [[ ! -e "$out/bin/stale-build" ]]
done
# 同时指定编译和打包目标时，编译步骤仍应在落盘前发现已下线的清单。
if run_make build-release package BINARY_NAME=stale-build >stale.log 2>&1; then
    echo 'accepted retired monitoring targets with explicit build-release' >&2
    exit 1
fi
grep -Fq 'order-service.test.yaml' stale.log
[[ ! -e output/bin/stale-build ]]
run_make -j2 package package-test OUTDIR="$work/new release" TEST_OUTDIR="$work/new test"
for out in "new release" "new test"; do
    diff -r "$targets" "$out/$targets"
done
mv retired.test.yaml "$targets/order-service.test.yaml"

# 单独编译以请求的平台为准，只有测试版携带文档标签。
for os in linux darwin; do
    run_make -j2 build-release build-test GOOS="$os" GOARCH=arm64 \
        OUTDIR="$work/$os-arm64" TEST_OUTDIR="$work/$os-arm64-test"
    release_info=$(go version -m "$os-arm64/bin/example")
    test_info=$(go version -m "$os-arm64-test/bin/example")
    for info in "$release_info" "$test_info"; do
        if [[ "$info" != *"GOOS=$os"* || "$info" != *'GOARCH=arm64'* ]]; then
            echo "expected $os/arm64, got: $info" >&2
            exit 1
        fi
    done
    [[ "$release_info" != *'-tags=with_openapi'* && "$test_info" == *'-tags=with_openapi'* ]]
done

# 完整部署包使用 Linux amd64 supervise，系统或架构不匹配均须在写入前拒绝。
for goal in package package-test; do
    for platform in linux/arm64 darwin/amd64; do
        if run_make "$goal" GOOS="${platform%/*}" GOARCH="${platform#*/}" \
            OUTDIR="$work/rejected" TEST_OUTDIR="$work/rejected-test" >rejected.log 2>&1; then
            echo "accepted $platform deployment package" >&2
            exit 1
        fi
        grep -q 'supervise' rejected.log
        [[ ! -e rejected && ! -e rejected-test ]]
    done
done

# 同一路径的不同写法不能混用；拒绝前不向该目录发布任何文件。
mkdir real
ln -s real alias
if run_make package OUTDIR="$work/real/shared" TEST_OUTDIR="$work/alias/./shared"; then
    echo 'accepted overlapping output directories' >&2
    exit 1
fi
[[ ! -e real/shared ]]
if run_make package OUTDIR="$work/real/new" TEST_OUTDIR="$work/missing/../alias/new/nested"; then exit 1; fi
if run_make package BINARY_NAME=control; then exit 1; fi
if run_make package BINARY_NAME=deploy_local_node.sh; then exit 1; fi
if run_make package BINARY_NAME=sync_files.sh; then exit 1; fi
# 让未修复的旧实现也只会写入临时目录；危险值只通过校验测试检查。
if run_make package OUTDIR="$work/release" TEST_OUTDIR=''; then exit 1; fi
if run_make package OUTDIR="$work/release" TEST_OUTDIR=/; then exit 1; fi

# 重打包只覆盖本次同名文件；旧程序、旧模板和用户文件均保留。
printf 'first: true\n' > conf.example/retired.yaml
run_make package
touch output/keep-me output/conf.example/local.yaml
mv conf.example/retired.yaml retired.yaml
printf 'env: {runMode: debug}\n' > conf.example/app.yaml
run_make package BINARY_NAME=renamed
[[ -e output/keep-me && -x output/bin/renamed && -x output/bin/example ]]
[[ -e output/conf.example/retired.yaml && -e output/conf.example/local.yaml ]]
grep -Fxq renamed output/bin/.binary-name
cmp conf.example/app.yaml output/conf.example/app.yaml
cmp "$template/control" output/bin/control

# 正式交付使用新的空目录。没有网关时仍需单独交付监控配置。
mv deploy/openresty saved-openresty
run_make package BINARY_NAME=renamed OUTDIR="$work/clean release"
[[ -x "clean release/bin/renamed" && ! -e "clean release/bin/example" ]]
[[ ! -e "clean release/conf.example/retired.yaml" && ! -e "clean release/.baize-package.json" ]]
[[ ! -e "clean release/deploy/openresty" ]]
diff -r deploy/monitoring "clean release/deploy/monitoring"

# SQLite 宿主需要使用目标平台的 C 编译器。
run_make build-release SERVICE_CGO_ENABLED=1 GOOS="$(go env GOHOSTOS)" GOARCH="$(go env GOHOSTARCH)" OUTDIR="$work/native"
[[ "$(go version -m "$work/native/bin/example")" == *'CGO_ENABLED=1'* ]]
