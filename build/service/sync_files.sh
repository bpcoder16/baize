#!/usr/bin/env bash
set -euo pipefail

readonly BACKUP_FILE_PREFIX="config"
readonly MAX_BACKUP_FILES=10

usage() {
  cat >&2 <<'USAGE'
Usage:
  sync_files.sh local --source /path/to/A --target /path/to/B [--backup /path/to/backup]
  sync_files.sh remote --source /path/to/A --target /path/to/B --hosts user@host1,user@host2
USAGE
}

fail() {
  echo "ERROR: $*" >&2
  usage
  exit 2
}

require_value() {
  local name=$1
  local value=${2:-}

  [[ -n "${value}" ]] || fail "${name} is required"
}

shell_quote() {
  local value=$1

  printf "'%s'" "$(sed "s/'/'\\\\''/g" <<< "${value}")"
}

parse_common_args() {
  SOURCE_DIR=""
  TARGET_DIR=""
  HOSTS=""
  BACKUP_DIR=""

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --source)
        [[ $# -ge 2 ]] || fail "--source requires a value"
        SOURCE_DIR=$2
        shift 2
        ;;
      --target)
        [[ $# -ge 2 ]] || fail "--target requires a value"
        TARGET_DIR=$2
        shift 2
        ;;
      --hosts)
        [[ $# -ge 2 ]] || fail "--hosts requires a value"
        HOSTS=$2
        shift 2
        ;;
      --backup)
        [[ $# -ge 2 ]] || fail "--backup requires a value"
        BACKUP_DIR=$2
        shift 2
        ;;
      -h|--help)
        usage
        exit 0
        ;;
      *)
        fail "unknown argument: $1"
        ;;
    esac
  done

  require_value "--source" "${SOURCE_DIR}"
  require_value "--target" "${TARGET_DIR}"
  [[ -d "${SOURCE_DIR}" ]] || fail "--source must be an existing directory: ${SOURCE_DIR}"
}

prune_backups() {
  local backup_dir=$1
  local backup_files=()
  local backup_file
  local backup_count
  local remove_count
  local i

  # 备份文件名包含创建时间戳，按文件名排序可稳定删除最早备份。
  while IFS= read -r backup_file; do
    backup_files+=("${backup_file}")
  done < <(find "${backup_dir}" -maxdepth 1 -type f -name "${BACKUP_FILE_PREFIX}.*.tar.gz" | sort)

  backup_count=${#backup_files[@]}
  (( backup_count <= MAX_BACKUP_FILES )) && return

  remove_count=$((backup_count - MAX_BACKUP_FILES))
  for ((i = 0; i < remove_count; i++)); do
    rm -f "${backup_files[$i]}"
  done
}

backup_source() {
  local source_dir=$1
  local backup_dir=$2
  local timestamp
  local backup_file
  local staging_dir

  mkdir -p "${backup_dir}"
  timestamp="$(date +%Y%m%d%H%M%S)"
  backup_file="${backup_dir}/${BACKUP_FILE_PREFIX}.${timestamp}.tar.gz"
  staging_dir="$(mktemp -d "${TMPDIR:-/tmp}/sync-files-backup.XXXXXX")"

  mkdir -p "${staging_dir}/${BACKUP_FILE_PREFIX}"
  cp -a "${source_dir}/." "${staging_dir}/${BACKUP_FILE_PREFIX}/"
  tar -czf "${backup_file}" -C "${staging_dir}" "${BACKUP_FILE_PREFIX}"
  rm -rf "${staging_dir}"
  prune_backups "${backup_dir}"
}

sync_local() {
  parse_common_args "$@"
  [[ -z "${HOSTS}" ]] || fail "--hosts is only supported for remote"

  if [[ -n "${BACKUP_DIR}" ]]; then
    backup_source "${SOURCE_DIR}" "${BACKUP_DIR}"
  fi

  mkdir -p "${TARGET_DIR}"
  cp -a "${SOURCE_DIR}/." "${TARGET_DIR}/"
}

sync_remote() {
  parse_common_args "$@"
  require_value "--hosts" "${HOSTS}"
  [[ -z "${BACKUP_DIR}" ]] || fail "--backup is only supported for local"

  local host
  local remote_hosts
  IFS=',' read -r -a remote_hosts <<< "${HOSTS}"
  for host in "${remote_hosts[@]}"; do
    require_value "host" "${host}"
    ssh "${host}" "mkdir -p $(shell_quote "${TARGET_DIR}")"
    tar -C "${SOURCE_DIR}" -cf - . | ssh "${host}" "tar -C $(shell_quote "${TARGET_DIR}") -xf -"
  done
}

main() {
  [[ $# -gt 0 ]] || fail "command is required"

  local command=$1
  shift

  case "${command}" in
    local)
      sync_local "$@"
      ;;
    remote)
      sync_remote "$@"
      ;;
    -h|--help)
      usage
      ;;
    *)
      fail "unknown command: ${command}"
      ;;
  esac
}

main "$@"
