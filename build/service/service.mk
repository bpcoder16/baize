# 在业务项目根目录直接执行 make 等同于 make package。Make 会自动读取 Makefile，无需加 -f Makefile。
.DEFAULT_GOAL := package

OUTDIR ?= $(CURDIR)/output
TEST_OUTDIR ?= $(CURDIR)/output-test
SWAG_FLAGS ?= --outputTypes go --parseFuncBody
export GO BINARY_NAME OPENAPI_MODULES OUTDIR TEST_OUTDIR BAIZE_TEMPLATE

.PHONY: package package-test openapi build-release build-test check-release check-output

build-release: check-output check-release
build-test: check-output openapi

package build-release: override out = $$OUTDIR
package-test build-test: override out = $$TEST_OUTDIR
build-release: override tags :=
build-test: override tags := with_openapi

# 目标平台只作用于服务编译和相同条件下的依赖检查。
export service_goos := $(or $(GOOS),linux)
export service_goarch := $(or $(GOARCH),amd64)
SERVICE_CGO_ENABLED ?= 0
export SERVICE_CGO_ENABLED
target_go = GOOS="$$service_goos" GOARCH="$$service_goarch" GOAMD64=v1 CGO_ENABLED="$$SERVICE_CGO_ENABLED" "$$GO"

# 已存在的符号链接按物理路径解析，尚未创建的子目录也参与重叠检查。
check-output:
	@set -eu; \
	invalid_name() { echo "Invalid BINARY_NAME: $$BINARY_NAME" >&2; exit 1; }; \
	case "$$BINARY_NAME" in ''|.|..|*/*|*[[:cntrl:]]*) invalid_name;; esac; \
	case "$$(printf '%s' "$$BINARY_NAME" | LC_ALL=C tr '[:upper:]' '[:lower:]')" in \
		control|supervise|deploy_local_node.sh|sync_files.sh|.binary-name) invalid_name;; esac; \
	resolve() ( \
		set -f; IFS=/; path=; case "$$1" in /*) ;; *) path=$$(pwd -P);; esac; \
		for part in $$1; do \
			case "$$part" in \
			''|.) continue;; \
			..) path=$${path%/*};; \
			*) path=$${path%/}/$$part; \
				if [ -L "$$path" ]; then path=$$(cd -P "$$path" && pwd -P) || exit 1; fi;; \
			esac; \
		done; printf '%s\n' "$${path:-/}"; \
	); \
	within() { case "$$1/" in "$${2%/}/"*) return 0;; *) return 1;; esac; }; \
	for dir in "$$OUTDIR" "$$TEST_OUTDIR"; do \
		case "$$dir" in *[![:space:]]*) ;; *) echo "Empty output directory" >&2; exit 1;; esac; \
	done; \
	release=$$(resolve "$$OUTDIR"); test_out=$$(resolve "$$TEST_OUTDIR"); project=$$(pwd -P); \
	if within "$$project" "$$release" || within "$$project" "$$test_out" || \
	   within "$$release" "$$test_out" || within "$$test_out" "$$release"; then \
		echo "Output directories must be separate and cannot contain the project root" >&2; exit 1; \
	fi

check-release:
	@deps=$$($(target_go) list -tags= -deps .) || exit $$?; \
	if printf '%s\n' "$$deps" | grep -Fxq 'github.com/swaggo/swag'; then \
		echo "Production depends on Swag; check untagged imports and generated files." >&2; exit 1; \
	fi

# 同一工作区共用一个暂存目录。所有模块生成、检查成功后再回收旧文件。
# 移入新文件前先更新归属清单，发布中断后仍能识别已写入的文件并重试。
openapi:
	@set -eu; export LC_ALL=C; stage=openapi/.baize-openapi.tmp; list=openapi/.baize-openapi.list; \
	if [ -z "$${OPENAPI_MODULES-}" ] && [ ! -e openapi ]; then exit 0; fi; \
	mkdir "$$stage" || { echo "Cannot start OpenAPI generation: check $$stage" >&2; exit 1; }; \
	trap 'rm -rf "$$stage"' EXIT; trap 'exit 1' HUP INT TERM; \
	old=/dev/null; \
	if [ -e "$$list" ]; then test -f "$$list"; old=$$list; \
	elif [ -f openapi/.baize-openapi.json ]; then \
		echo "Migrate the Files entries in openapi/.baize-openapi.json to $$list (one name per line)" >&2; exit 1; fi; \
	set -f; \
	for module in $${OPENAPI_MODULES?set OPENAPI_MODULES}; do \
		case "$$module" in swagger|[0-9]*|*[!A-Za-z0-9_]*) echo "Invalid OpenAPI module: $$module" >&2; exit 1;; esac; \
		GOOS= GOARCH= "$$GO" run github.com/swaggo/swag/cmd/swag@v1.16.6 init $(SWAG_FLAGS) \
			--generalInfo "openapi/$$module.go" --parseInternal --parseExtension "module-$$module" \
			--instanceName "$$module" --packageName openapi --output "$$stage"; \
		doc="$$stage/$${module}_docs.go"; \
		{ printf '//go:build with_openapi\n\n'; cat "$$doc"; } > "$$stage/.tagged"; mv "$$stage/.tagged" "$$doc"; \
	done; set +f; \
	next="$$stage/.list"; : > "$$next"; \
	for file in "$$stage"/*; do [ ! -f "$$file" ] || printf '%s\n' "$${file##*/}" >> "$$next"; done; \
	awk '!/^[A-Za-z_][A-Za-z0-9_]*_(docs\.go|swagger\.(json|ya?ml))$$/ \
		{ print "Invalid OpenAPI filename: " $$0 > "/dev/stderr"; exit 1 }' "$$old" "$$next"; \
	while IFS= read -r name; do \
		dest="openapi/$$name"; \
		if [ -e "$$dest" ] || [ -L "$$dest" ]; then \
			if [ -d "$$dest" ] || ! grep -Fxq "$$name" "$$old"; then \
				echo "Refusing to overwrite $$dest; check the OpenAPI file list" >&2; exit 1; fi; \
		fi; \
	done < "$$next"; \
	while IFS= read -r name || [ -n "$$name" ]; do \
		grep -Fxq "$$name" "$$next" || rm -f "openapi/$$name"; \
	done < "$$old"; \
	mv -f "$$next" "$$list"; \
	while IFS= read -r name; do mv -f "$$stage/$$name" "openapi/$$name"; done < "$$list"

# 显式指定标签，避免生产包从 GOFLAGS 继承 with_openapi。
build-release build-test:
	mkdir -p "$(out)/bin"
	@$(target_go) version
	$(target_go) build -tags="$(tags)" -o "$(out)/bin/$$BINARY_NAME" .

# 随包的 supervise 是 Linux amd64 程序。其他平台只提供单独编译目标。
ifeq ($(service_goos)/$(service_goarch),linux/amd64)
package: build-release
package-test: build-test

# 只覆盖本次同名文件。正式交付使用空目录，部署中的配置、日志及状态由宿主管理。
package package-test:
	mkdir -p "$(out)/conf.example" "$(out)/log" "$(out)/status/$$BINARY_NAME"
	cp -R conf.example/. "$(out)/conf.example/"
	@if [ -d deploy/openresty ]; then \
		mkdir -p "$(out)/deploy/openresty" && \
		cp -R deploy/openresty/. "$(out)/deploy/openresty/"; \
	fi
	install -m 755 "$$BAIZE_TEMPLATE/control" "$$BAIZE_TEMPLATE/supervise" "$$BAIZE_TEMPLATE/deploy_local_node.sh" "$$BAIZE_TEMPLATE/sync_files.sh" "$(out)/bin/"
	printf '%s\n' "$$BINARY_NAME" > "$(out)/bin/.binary-name"
else
package package-test:
	$(error Deployment packages require GOOS=linux GOARCH=amd64 for supervise. Use build-release or build-test to compile the service binary)
endif
