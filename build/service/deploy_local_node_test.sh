#!/usr/bin/env bash
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/deploy_local_node.sh
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export SERVICE_DIR="$work/app" work PATH="$work/path:$PATH"
mkdir -p "$SERVICE_DIR/bin" "$work/path"

cat > "$SERVICE_DIR/bin/control" <<'SH'
#!/usr/bin/env bash
set -eu
echo "$*" >> "$work/actions"
[[ $# == 1 ]]
case "$1" in
    drain) touch "$work/drain" ;;
    restart) [[ -f $work/drain && $scenario != restart_error ]] ;;
    undrain) rm "$work/drain" ;;
    *) exit 2 ;;
esac
SH
cat > "$work/path/sleep" <<'SH'
#!/usr/bin/env bash
echo "sleep $1" >> "$work/actions"
[[ $scenario != recovery_error || $1 != 10 ]]
SH
chmod +x "$SERVICE_DIR/bin/control" "$work/path/sleep"

for scenario in success restart_error recovery_error; do
    export scenario
    rm -f "$work/drain"
    : > "$work/actions"
    rc=0
    bash "$script" > "$work/log" 2>&1 || rc=$?
    expected=$'drain\nsleep 30\nrestart'
    case "$scenario" in
        success) expected+=$'\nundrain\nsleep 10'; [[ $rc == 0 && ! -e $work/drain ]] ;;
        restart_error) [[ $rc != 0 && -f $work/drain ]] ;;
        recovery_error) expected+=$'\nundrain\nsleep 10\ndrain'; [[ $rc != 0 && -f $work/drain ]] ;;
    esac
    if [[ $(cat "$work/actions") != "$expected" ]]; then
        cat "$work/log" "$work/actions" >&2
        exit 1
    fi
done
echo 'deploy_local_node_test: ok'
