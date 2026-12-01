#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TEST_DIR="$(mktemp -d)"
trap 'rm -rf "${TEST_DIR}"' EXIT
WORK_DIR="${TEST_DIR}/output with spaces"
MOCK_NAME="custom service"
mkdir -p "${WORK_DIR}/bin" "${TEST_DIR}/elsewhere"
cp "${ROOT_DIR}/control" "${WORK_DIR}/bin/control"
printf '%s\n' "${MOCK_NAME}" > "${WORK_DIR}/bin/.binary-name"
cat > "${WORK_DIR}/bin/${MOCK_NAME}" <<'SERVICE'
#!/usr/bin/env bash
if [[ ${1:-} == --health-targets ]]; then
    case ${MOCK_TARGETS:-all} in
        error) exit 1 ;;
        empty) exit 0 ;;
    esac
    printf 'http\thttp://127.0.0.1:1000/health\nrealtime:a\thttp://127.0.0.1:2000/health\nrealtime:b\thttp://[::1]:3000/health\n'
    exit 0
fi
printf '%s\n' "${PWD}" > "${WORK_DIR}/service.cwd"
printf '%s\n' "$0" > "${WORK_DIR}/service.command"
if [[ -z "${MOCK_PROCESS_AFTER:-}" ]]; then
    touch "${WORK_DIR}/service.running"
fi
SERVICE

# 模拟 supervise、进程表和监听端口；测试不启动服务或向真实进程发信号。
cat > "${WORK_DIR}/bin/supervise" <<'SUPERVISE'
#!/usr/bin/env bash
printf '%s\n' "${PWD}" > "${WORK_DIR}/supervise.cwd"
printf '%s\n' "$@" > "${WORK_DIR}/supervise.args"
printf 'start\n' >> "${WORK_DIR}/supervise.calls"
if [[ ${MOCK_LAUNCH_FAIL:-0} == 1 ]]; then
    exit 1
fi
touch "${WORK_DIR}/supervise.running"
while [[ $# -gt 0 ]]; do
    case "$1" in
        -f)
            # 旧的命令字符串仅按空白拆分，不解释 Shell 引号。
            IFS=$' \t' read -r -a command_args <<< "$2"
            shift 2
            ;;
        -p|-t|-e) shift 2 ;;
        -a) shift ;;
        --)
            shift
            command_args=("$@")
            break
            ;;
        *) exit 1 ;;
    esac
done
"${command_args[@]}" > "${WORK_DIR}/service.stdout" 2> "${WORK_DIR}/service.stderr"
SUPERVISE
chmod +x "${WORK_DIR}/bin/control" "${WORK_DIR}/bin/supervise" "${WORK_DIR}/bin/${MOCK_NAME}"

ps() {
    # 同名前缀的其他服务及守护进程不应被识别为本服务。
    printf '900099 %s/bin/supervise -f %s/bin/%s-helper -p %s/status/%s-helper -t 60\n' "${WORK_DIR}" "${WORK_DIR}" "${MOCK_NAME}" "${WORK_DIR}" "${MOCK_NAME}"
    printf '900098 %s/bin/%s-helper\n' "${WORK_DIR}" "${MOCK_NAME}"
    if [[ -f "${WORK_DIR}/supervise.running" ]]; then
        printf '900001 %s/bin/supervise -f %s/bin/%s -p %s/status/%s -t 60\n' "${WORK_DIR}" "${WORK_DIR}" "${MOCK_NAME}" "${WORK_DIR}" "${MOCK_NAME}"
    fi
    if [[ -f "${WORK_DIR}/service.running" ]]; then
        printf '900002 %s/bin/%s\n' "${WORK_DIR}" "${MOCK_NAME}"
    fi
    return 0
}

# 在未安装 GNU timeout 的开发环境也可验证发现命令接收的剩余预算。
if ! command -v timeout >/dev/null; then
    timeout() {
        [[ $1 == -s && $2 == KILL && $3 -gt 0 ]] || return 2
        shift 3
        "$@"
    }
    export -f timeout
fi

curl() {
    [[ "$*" == *"PIXIU-Log-Id: deployment-probe"* ]] || return 1
    local url=${!#} target code=200 arg format
    for arg; do
        if [[ $arg == *'%{http_code}' ]]; then
            format=$arg
            break
        fi
    done
    case "$url" in
        http://127.0.0.1:1000/health) target=http ;;
        http://127.0.0.1:2000/health) target=ws_a ;;
        'http://[::1]:3000/health') target=ws_b ;;
        *) return 1 ;;
    esac
    echo "$target" >> "${WORK_DIR}/checks"
    if [[ ${MOCK_HEALTH:-} == retry && $target != ws_b && ! -e "${WORK_DIR}/seen-$target" ]]; then
        touch "${WORK_DIR}/seen-$target"
        if [[ $target == http ]]; then code=000; else code=503; fi
    elif [[ ${MOCK_HEALTH:-} == bad ]]; then
        code=302
    elif [[ ${MOCK_HEALTH:-} == transport ]]; then
        code=000
    fi
    if [[ $code == 000 ]]; then
        printf 'curl: (7) Failed to connect\n' >&2
    fi
    printf '%s' "${format//'%{http_code}'/$code}"
    [[ $code != 000 ]] || return 7
}

kill() {
    local signal=$1
    local pid=$2
    local marker
    case "${pid}" in
        900001) marker="${WORK_DIR}/supervise.running" ;;
        900002) marker="${WORK_DIR}/service.running" ;;
        *)
            [[ "${signal}" == "-0" ]] || return 1
            # 启动进程退出后，守护进程保留不同的 PID。
            wait "${pid}" 2>/dev/null
            return 1
            ;;
    esac
    if [[ "${signal}" == "-0" ]]; then
        [[ -f "${marker}" ]]
        return $?
    fi
    case "${signal}" in
        -9|-KILL)
            printf 'KILL %s\n' "${pid}" >> "${WORK_DIR}/signals"
            rm -f "${marker}"
            ;;
        -15|-TERM)
            printf 'TERM %s\n' "${pid}" >> "${WORK_DIR}/signals"
            touch "${WORK_DIR}/terminating"
            ;;
        *) return 1 ;;
    esac
}

sleep() {
    if [[ -f "${WORK_DIR}/terminating" ]]; then
        MOCK_TICKS=$((${MOCK_TICKS:-0} + 1))
        if [[ "${MOCK_HANG:-0}" == "0" && "${MOCK_TICKS}" -ge 2 ]]; then
            rm -f "${WORK_DIR}/service.running" "${WORK_DIR}/terminating"
        fi
    else
        MOCK_START_SECONDS=$((${MOCK_START_SECONDS:-0} + $1))
        printf '%s\n' "$1" >> "${WORK_DIR}/startup.sleeps"
        if (( MOCK_START_SECONDS == ${MOCK_PROCESS_AFTER:-0} )); then
            touch "${WORK_DIR}/service.running"
        fi
        SECONDS=$((SECONDS + ${MOCK_CLOCK_STEP:-0}))
    fi
}

export -f ps curl kill sleep
export WORK_DIR MOCK_NAME
export PROCESS_NAME=unrelated PORT_MAIN=1
cd "${TEST_DIR}/elsewhere"

run_control() {
    "${WORK_DIR}/bin/control" "$@" > "${WORK_DIR}/result.log" 2>&1
}

fail() {
    cat "${WORK_DIR}/result.log" >&2
    if [[ -f "${WORK_DIR}/service.stderr" ]]; then
        cat "${WORK_DIR}/service.stderr" >&2
    fi
    echo "FAIL: $*" >&2
    exit 1
}

# 自定义程序名及部署目录，并防止已存在但尚未监听的进程被重复启动。
MOCK_HEALTH=retry run_control start || fail "start should wait for health after supervise detaches"
if grep -Eq 'Health failed:|^curl:' "${WORK_DIR}/result.log" "${WORK_DIR}/log/control.log"; then
    fail "recovered startup probes should be silent"
fi
run_control status || fail "status should check all health targets"
[[ "$(cat "${WORK_DIR}/supervise.cwd")" == "${WORK_DIR}" ]] || fail "service should start in the output directory"
[[ "$(cat "${WORK_DIR}/service.cwd")" == "${WORK_DIR}" ]] || fail "service should run in the output directory"
[[ "$(cat "${WORK_DIR}/service.command")" == "${WORK_DIR}/bin/${MOCK_NAME}" ]] || fail "start should execute the packaged binary by its absolute path"
grep -Fx -- "${WORK_DIR}/bin/${MOCK_NAME}" "${WORK_DIR}/supervise.args" >/dev/null || fail "supervise should receive the executable path as one argument"
# 已存在的进程复用启动检查。前两轮分别在第一个和第二个目标失败。
: > "${WORK_DIR}/checks"
rm -f "${WORK_DIR}/seen-http" "${WORK_DIR}/seen-ws_a"
MOCK_HEALTH=retry run_control start || fail "start should wait for the existing process to become healthy"
[[ "$(cat "${WORK_DIR}/checks")" == $'http\nhttp\nws_a\nhttp\nws_a\nws_b' ]] || fail "each health round must restart from the first target"
[[ "$(wc -l < "${WORK_DIR}/supervise.calls")" -eq 1 ]] || fail "startup should not duplicate a warming process"
: > "${WORK_DIR}/checks"
if MOCK_HEALTH=transport run_control status; then fail "status should report an unhealthy service"; fi
[[ "$(cat "${WORK_DIR}/checks")" == http ]] || fail "status should check one round"
grep -Fq 'WARNING: Health failed: http http://127.0.0.1:1000/health (curl: (7) Failed to connect)' "${WORK_DIR}/result.log" ||
    fail "status should include the transport error in its warning"
if grep -q '^curl:' "${WORK_DIR}/result.log"; then fail "status should not duplicate the transport error"; fi

# HTTP 端口关闭后仍等待进程清理，先停止守护进程，再只发送一次 SIGTERM。
run_control stop || fail "stop failed"
[[ ! -e "${WORK_DIR}/service.running" ]] || fail "stop should wait for process cleanup"
[[ "$(cat "${WORK_DIR}/signals")" == $'KILL 900001\nTERM 900002' ]] || fail "graceful shutdown should send only the expected signals"

if MOCK_LAUNCH_FAIL=1 run_control start; then fail "unsuccessful supervisor launch should fail"; fi
grep -Fq 'Start failed: could not launch supervise' "${WORK_DIR}/result.log" || fail "startup should report the launch error"

# 进程未在优雅退出期限内结束时，再发送一次 SIGKILL。
rm -f "${WORK_DIR}/signals" "${WORK_DIR}/terminating"
touch "${WORK_DIR}/service.running"
MOCK_HANG=1 run_control stop || fail "stop should force exit when the graceful timeout expires"
[[ ! -e "${WORK_DIR}/service.running" ]] || fail "forced shutdown should stop the service"
[[ "$(cat "${WORK_DIR}/signals")" == $'TERM 900002\nKILL 900002' ]] || fail "timeout should send SIGTERM followed by SIGKILL once"

rm -f "${WORK_DIR}/terminating" "${WORK_DIR}/signals"
rm -f "${WORK_DIR}/seen-http" "${WORK_DIR}/seen-ws_a"
MOCK_PROCESS_AFTER=20 MOCK_HEALTH=retry run_control restart || fail "restart should wait for a late process and check its health"
if grep -Eq 'Health failed:|^curl:' "${WORK_DIR}/result.log" "${WORK_DIR}/log/control.log"; then
    fail "recovered restart probes should be silent"
fi
[[ "$(cat "${WORK_DIR}/service.command")" == "${WORK_DIR}/bin/${MOCK_NAME}" ]] || fail "restart should use the packaged name"

# 已在运行的进程持续返回非 200。模拟 sleep 不消耗实际秒数，先触发轮数上限。
: > "${WORK_DIR}/checks"
: > "${WORK_DIR}/startup.sleeps"
if MOCK_HEALTH=bad run_control start; then fail "unhealthy process should time out"; fi
[[ "$(wc -l < "${WORK_DIR}/checks")" -eq 900 ]] || fail "expected exactly 900 rounds"
awk '$0 != 1 { exit 1 } END { if (NR != 899) exit 1 }' "${WORK_DIR}/startup.sleeps" || fail "only sleep between rounds"
grep -Fq 'Start failed: reached startup limit (900s or 900 rounds). Health failed: http http://127.0.0.1:1000/health (HTTP 302)' "${WORK_DIR}/result.log" ||
    fail "startup timeout should report the last health error"
[[ "$(grep -cF 'Health failed:' "${WORK_DIR}/result.log")" -eq 1 ]] || fail "startup timeout should log the probe error once"

# 首轮失败后推进 Bash 时钟，后续轮次须受同一截止时间约束。
: > "${WORK_DIR}/checks"
if MOCK_HEALTH=bad MOCK_CLOCK_STEP=900 run_control start; then fail "elapsed deadline should stop checks"; fi
[[ "$(cat "${WORK_DIR}/checks")" == http ]] || fail "no checks should run after the deadline"

for targets in error empty; do
    : > "${WORK_DIR}/checks"
    if MOCK_TARGETS=$targets run_control start; then fail "unavailable targets should fail startup"; fi
    [[ ! -s "${WORK_DIR}/checks" ]] || fail "no request should be sent without targets"
done
if run_control restart --process-only; then fail "obsolete arguments should fail before stopping"; fi
run_control status || fail "invalid restart arguments must leave the service running"
echo 'control_test: ok'
