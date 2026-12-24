#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/../.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
module=github.com/bpcoder16/baize
version=v0.0.0-cli-smoke
source_dir="$work/src/$module@$version"
proxy_dir="$work/proxy/$module/@v"
mkdir -p "$source_dir" "$proxy_dir"

# 用工作树的源码和资源制作临时模块，未发布的改动也能走真实版本解析和 tidy。
git ls-files -co --exclude-standard -z -- '*.go' '*.tmpl' go.mod go.sum build/service conf.example |
    while IFS= read -r -d '' file; do
        if [[ -f "$file" ]]; then printf '%s\0' "$file"; fi
    done | tar -cf - --null -T - | tar -xf - -C "$source_dir"
(cd "$work/src" && zip -qrD "$proxy_dir/$version.zip" "$module@$version")
cp "$source_dir/go.mod" "$proxy_dir/$version.mod"
printf '{"Version":"%s","Time":"2000-01-01T00:00:00Z"}\n' "$version" > "$proxy_dir/$version.info"

cache=$(go env GOMODCACHE)
proxy=$(go env GOPROXY)
export GOPROXY="file://$work/proxy,file://$cache/cache/download,$proxy"
export GOMODCACHE="$work/modcache" GOWORK=off GOFLAGS=-modcacherw
export GONOSUMDB="$module,$(go env GONOSUMDB)" GONOPROXY=none
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
export GIT_AUTHOR_NAME=Baize GIT_AUTHOR_EMAIL=baize@example.com
export GIT_COMMITTER_NAME="$GIT_AUTHOR_NAME" GIT_COMMITTER_EMAIL="$GIT_AUTHOR_EMAIL"
unset GO GOOS GOARCH BAIZE_TEMPLATE BINARY_NAME OUTDIR TEST_OUTDIR SERVICE_CGO_ENABLED

cd "$work"
go mod init smoke-driver
go mod edit -require="$module@$version"
go build -mod=mod -o "$work/baize" "$module/cmd/baize"
[[ "$(./baize version)" == "baize $version" ]]
./baize new --help 2>&1 | grep -w httpcall >/dev/null
./baize new --help 2>&1 | grep -w pprof >/dev/null
./baize new --help 2>&1 | grep -w prometheus >/dev/null
./baize new --resource httpcall --resource httpcall:orders smoke-httpcall
(
    cd smoke-httpcall
    # 一次性任务只装配出站客户端，启动时不需要下游在线。
    cp -R conf.example conf
    go run .
    cat > httpcall_test.go <<'EOF'
package main

import (
	"testing"

	"smoke-httpcall/bootstrap"
	"smoke-httpcall/internal/infra/httpcall"

	"github.com/bpcoder16/pixiu/lifecycle"
)

func TestHTTPCall(t *testing.T) {
	var stack lifecycle.Stack
	defer stack.Close()
	if err := bootstrap.NewPlan().Resources[0].Init("conf", &stack); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	req := httpcall.DefaultRequest(ctx)
	if req == httpcall.DefaultRequest(ctx) || req.Context() != ctx || httpcall.OrdersRequest(ctx).Context() != ctx {
		t.Fatal("每次调用都应创建绑定当前上下文的新请求")
	}
	if httpcall.DefaultClient() == httpcall.OrdersClient() {
		t.Fatal("默认实例与 orders 应使用不同客户端")
	}
}
EOF
    go test .
)

./baize new --resource sqlite --resource sqlite:cache smoke-sqlite
(
    cd smoke-sqlite
    # 空白工程的 main 尚未引用仓储包，单独编译以验证生成的会话入口。
    go build ./internal/repository
    # 本机运行一次性任务，验证 CGO 驱动能打开两个内存库。
    make build-release GOOS="$(go env GOHOSTOS)" GOARCH="$(go env GOHOSTARCH)"
    cp -R conf.example conf
    ./output/bin/smoke-sqlite
)

./baize new --resource mysql:orders --resource postgresql --resource redis --resource nats:events \
    --resource clickhouse --resource clickhouse:events --resource httpcall:orders \
    --resource elasticsearch-v7 --resource elasticsearch-v8 --resource elasticsearch-v9 \
    --resource aliyunossx --resource aliyunstsx --resource aliyunesx \
    --service http --service cron --service pprof --service prometheus \
    --service nats-consumer:events --service realtime:con smoke-shop

cd smoke-shop
go build ./...
make package GOOS=linux GOARCH=amd64
cmp "$source_dir/conf.example/pprof.yaml" output/conf.example/pprof.yaml
cmp "$source_dir/conf.example/prometheus.yaml" output/conf.example/prometheus.yaml
target=deploy.example/monitoring/config/prometheus/scrape.d/targets/baize/smoke-shop.prod.yaml
grep -Fxq '    service: "smoke-shop"' "$target"
grep -Fq 'server_name smoke-shop.example.invalid;' deploy.example/openresty/conf.d/10-smoke-shop.conf
[[ ! -e deploy && ! -e output/deploy && ! -e output/deploy.example ]]
binary=output/bin/smoke-shop
[[ -x "$binary" && "$(cat output/bin/.binary-name)" == smoke-shop ]]
info=$(go version -m "$binary")
grep -Fxq $'\tpath\tsmoke-shop' <<< "$info"
grep -Fxq $'\tbuild\tGOOS=linux' <<< "$info"
grep -Fxq $'\tbuild\tGOARCH=amd64' <<< "$info"
