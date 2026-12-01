#!/usr/bin/env bash
set -euo pipefail

SYNC_SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/sync_files.sh"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

[[ -f "${SYNC_SCRIPT}" ]] || fail "sync_files.sh should exist"

assert_help() {
  local output

  output="$(bash "${SYNC_SCRIPT}" "$@" 2>&1)" || fail "help should exit 0: $*"
  grep -q "Usage:" <<< "${output}" || fail "help should print usage: $*"
  grep -q "sync_files.sh local --source /path/to/A --target /path/to/B" <<< "${output}" || fail "help should include local example: $*"
  grep -q "\[--backup /path/to/backup\]" <<< "${output}" || fail "help should include backup option: $*"
  grep -q "sync_files.sh remote --source /path/to/A --target /path/to/B --hosts user@host1,user@host2" <<< "${output}" || fail "help should include remote example: $*"
}

assert_help --help
assert_help local --help
assert_help remote --help

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/sync-files-test.XXXXXX")"
cleanup() {
  rm -rf "${WORK_DIR}"
}
trap cleanup EXIT

SOURCE_DIR="${WORK_DIR}/source"
TARGET_DIR="${WORK_DIR}/target"
BACKUP_DIR="${WORK_DIR}/backup"
MISSING_BACKUP_DIR="${WORK_DIR}/missing-backup"
mkdir -p "${SOURCE_DIR}/nested" "${TARGET_DIR}"
printf "new\n" > "${SOURCE_DIR}/file.txt"
printf "nested\n" > "${SOURCE_DIR}/nested/item.txt"
printf "old\n" > "${TARGET_DIR}/file.txt"
printf "keep\n" > "${TARGET_DIR}/extra.txt"

bash "${SYNC_SCRIPT}" local --source "${SOURCE_DIR}" --target "${TARGET_DIR}"

[[ "$(cat "${TARGET_DIR}/file.txt")" == "new" ]] || fail "local copy should overwrite existing files"
[[ "$(cat "${TARGET_DIR}/nested/item.txt")" == "nested" ]] || fail "local copy should include nested files"
[[ "$(cat "${TARGET_DIR}/extra.txt")" == "keep" ]] || fail "local copy should not delete extra target files"

bash "${SYNC_SCRIPT}" local --source "${SOURCE_DIR}" --target "${TARGET_DIR}" --backup "${MISSING_BACKUP_DIR}"
[[ -d "${MISSING_BACKUP_DIR}" ]] || fail "backup should create missing backup directory"
missing_backup_count="$(find "${MISSING_BACKUP_DIR}" -maxdepth 1 -type f -name 'config.*.tar.gz' | wc -l | tr -d ' ')"
[[ "${missing_backup_count}" == "1" ]] || fail "backup should create one tar file in missing backup directory"

mkdir -p "${BACKUP_DIR}"
for i in $(seq 1 10); do
  printf "old-%s\n" "${i}" > "${BACKUP_DIR}/config.200001010000$(printf "%02d" "${i}").tar.gz"
done
printf "manual\n" > "${BACKUP_DIR}/manual.tar.gz"

bash "${SYNC_SCRIPT}" local --source "${SOURCE_DIR}" --target "${TARGET_DIR}" --backup "${BACKUP_DIR}"

backup_count="$(find "${BACKUP_DIR}" -maxdepth 1 -type f -name 'config.*.tar.gz' | wc -l | tr -d ' ')"
[[ "${backup_count}" == "10" ]] || fail "backup should keep at most 10 config tar files, got ${backup_count}"
[[ ! -f "${BACKUP_DIR}/config.20000101000001.tar.gz" ]] || fail "backup should remove the oldest config tar file"
[[ -f "${BACKUP_DIR}/manual.tar.gz" ]] || fail "backup cleanup should not delete unrelated tar files"

new_backup="$(find "${BACKUP_DIR}" -maxdepth 1 -type f -name 'config.*.tar.gz' | sort | tail -n 1)"
[[ "$(basename "${new_backup}")" =~ ^config\.[0-9]{14}\.tar\.gz$ ]] || fail "backup filename should use config.YYYYMMDDhhmmss.tar.gz"

tar -tzf "${new_backup}" | grep -qx "config/file.txt" || fail "backup tar should include source root files under config directory"
tar -tzf "${new_backup}" | grep -qx "config/nested/item.txt" || fail "backup tar should include nested source files under config directory"

FAKE_BIN="${WORK_DIR}/bin"
SSH_LOG="${WORK_DIR}/ssh.log"
SCP_LOG="${WORK_DIR}/scp.log"
export SSH_LOG
export SCP_LOG
mkdir -p "${FAKE_BIN}"
cat > "${FAKE_BIN}/ssh" <<'FAKE_SSH'
#!/usr/bin/env bash
{
  printf "argc=%s\n" "$#"
  for arg in "$@"; do
    printf "arg=%s\n" "$arg"
  done
  printf "%s\n" "---"
} >> "${SSH_LOG}"

if [[ "$#" -ge 2 && "$2" == tar\ -C* ]]; then
  cat > /dev/null
fi
FAKE_SSH
cat > "${FAKE_BIN}/scp" <<'FAKE_SCP'
#!/usr/bin/env bash
{
  printf "argc=%s\n" "$#"
  for arg in "$@"; do
    printf "arg=%s\n" "$arg"
  done
  printf "%s\n" "---"
} >> "${SCP_LOG}"
FAKE_SCP
chmod +x "${FAKE_BIN}/ssh"
chmod +x "${FAKE_BIN}/scp"

PATH="${FAKE_BIN}:${PATH}" bash "${SYNC_SCRIPT}" remote --source "${SOURCE_DIR}" --target "/data/output" --hosts "user@host1,user@host2"

EXPECTED_SSH_LOG="${WORK_DIR}/expected-ssh.log"
cat > "${EXPECTED_SSH_LOG}" <<'EOF'
argc=2
arg=user@host1
arg=mkdir -p '/data/output'
---
argc=2
arg=user@host1
arg=tar -C '/data/output' -xf -
---
argc=2
arg=user@host2
arg=mkdir -p '/data/output'
---
argc=2
arg=user@host2
arg=tar -C '/data/output' -xf -
---
EOF

cmp -s "${EXPECTED_SSH_LOG}" "${SSH_LOG}" || {
  echo "Expected ssh log:" >&2
  cat "${EXPECTED_SSH_LOG}" >&2
  echo "Actual ssh log:" >&2
  cat "${SSH_LOG}" >&2
  fail "remote copy should create target directory and extract tar on each host"
}

[[ ! -s "${SCP_LOG}" ]] || fail "remote copy should not call scp"

echo "sync_files_test: ok"
