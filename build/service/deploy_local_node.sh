#!/usr/bin/env bash
set -euo pipefail

if (( $# != 0 )); then
    echo "Usage: $0" >&2
    exit 2
fi
cd "${SERVICE_DIR:-$(dirname "$0")/..}"

echo 'Draining this node'
./bin/control drain
# 给 OpenResty 的 /ready 探测和在途请求留出摘流时间。
sleep 30
echo 'Restarting this node'
./bin/control restart

# 恢复接流的等待期间若发布中断，重新写入摘流标记。
restore_drain() {
    local rc=$?
    trap - EXIT
    if ! ./bin/control drain; then
        echo 'Failed to restore the drain marker; check this node manually' >&2
    fi
    exit "$rc"
}
trap restore_drain EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP
./bin/control undrain
sleep 10
trap - EXIT INT TERM HUP
echo 'Local node deployment complete'
