#!/usr/bin/env bash
# @@License : MIT
# tests/database_test.sh — Verify a configured remote database driver against a live database.

set -euo pipefail

DATABASE_TEST_SCRIPT_DIR="$(cd -- "$(dirname -- "$0")" && pwd -P)"
DATABASE_TEST_PROJECT_DIR="$(cd -- "${DATABASE_TEST_SCRIPT_DIR}/.." && pwd -P)"
DATABASE_TEST_PROJECT_NAME="$(awk -F': *' '$1 == "project_name" { print $2; exit }' "${DATABASE_TEST_PROJECT_DIR}/IDEA.md")"
DATABASE_TEST_PROJECT_ORG="$(awk -F': *' '$1 == "project_org" { print $2; exit }' "${DATABASE_TEST_PROJECT_DIR}/IDEA.md")"
DATABASE_TEST_INTERNAL_NAME="$(awk -F': *' '$1 == "internal_name" { print $2; exit }' "${DATABASE_TEST_PROJECT_DIR}/IDEA.md")"
DATABASE_TEST_DRIVER="${CAIRNBIN_TEST_DB_DRIVER:-}"
DATABASE_TEST_URL="${CAIRNBIN_TEST_DB_URL:-}"
DATABASE_TEST_TOKEN="${CAIRNBIN_TEST_DB_TOKEN:-}"
DATABASE_TEST_NETWORK="${CAIRNBIN_TEST_DB_NETWORK:-}"
DATABASE_TEST_TIMEOUT="${DATABASE_TEST_TIMEOUT:-${DOCKER_TIMEOUT:-3600}}"
DATABASE_TEST_TMP_ROOT="${TMPDIR:-$HOME/.local/tmp}"
DATABASE_TEST_PROJECT_TMP_DIR="${DATABASE_TEST_TMP_ROOT}/${DATABASE_TEST_PROJECT_ORG}/${DATABASE_TEST_INTERNAL_NAME}"
DATABASE_TEST_RUN_DIR=""
DATABASE_TEST_CONTAINER_NAME=""

__cleanup() {
  if [[ -n "${DATABASE_TEST_CONTAINER_NAME}" ]]; then
    timeout -k 30 60 docker stop --time 10 "${DATABASE_TEST_CONTAINER_NAME}" >/dev/null 2>&1 || true
    timeout -k 30 60 docker rm -v -- "${DATABASE_TEST_CONTAINER_NAME}" >/dev/null 2>&1 || true
  fi
  if [[ -n "${DATABASE_TEST_RUN_DIR}" && -d "${DATABASE_TEST_RUN_DIR}" ]]; then
    rm -r -- "${DATABASE_TEST_RUN_DIR}"
  fi
}
trap __cleanup EXIT INT TERM

if [[ -z "${DATABASE_TEST_PROJECT_NAME}" || -z "${DATABASE_TEST_PROJECT_ORG}" || -z "${DATABASE_TEST_INTERNAL_NAME}" ]]; then
  printf '[FAIL] project_name, project_org, and internal_name must be set in IDEA.md\n' >&2
  exit 1
fi
if [[ -z "${DATABASE_TEST_DRIVER}" || -z "${DATABASE_TEST_URL}" ]]; then
  printf '[FAIL] CAIRNBIN_TEST_DB_DRIVER and CAIRNBIN_TEST_DB_URL are required\n' >&2
  exit 2
fi
case "${DATABASE_TEST_DRIVER}" in
  libsql | turso | postgres | postgresql | pgx | mysql | mariadb | mssql | sqlserver) ;;
  *)
    printf '[FAIL] unsupported remote database driver: %s\n' "${DATABASE_TEST_DRIVER}" >&2
    exit 2
    ;;
esac
if [[ "${DATABASE_TEST_URL}" == *$'\n'* || "${DATABASE_TEST_URL}" == *$'\r'* || "${DATABASE_TEST_TOKEN}" == *$'\n'* || "${DATABASE_TEST_TOKEN}" == *$'\r'* ]]; then
  printf '[FAIL] database URL and token must each fit on one line\n' >&2
  exit 2
fi
if [[ -n "${DATABASE_TEST_NETWORK}" && ! "${DATABASE_TEST_NETWORK}" =~ ^[A-Za-z0-9_.-]+$ ]]; then
  printf '[FAIL] CAIRNBIN_TEST_DB_NETWORK contains unsupported characters\n' >&2
  exit 2
fi

mkdir -p "${DATABASE_TEST_PROJECT_TMP_DIR}/runs" "${DATABASE_TEST_PROJECT_TMP_DIR}/go/mod" "${DATABASE_TEST_PROJECT_TMP_DIR}/go/build"
DATABASE_TEST_RUN_DIR="$(mktemp -d "${DATABASE_TEST_PROJECT_TMP_DIR}/runs/${DATABASE_TEST_INTERNAL_NAME}-XXXXXX")"
mkdir -p "${DATABASE_TEST_RUN_DIR}/go-tmp"
chmod 700 "${DATABASE_TEST_RUN_DIR}"
DATABASE_TEST_SUFFIX="$(head -c4 /dev/urandom | od -An -tx1 | tr -d ' \n')"
DATABASE_TEST_CONTAINER_NAME="${DATABASE_TEST_PROJECT_NAME}-${DATABASE_TEST_SUFFIX}"
DATABASE_TEST_NETWORK_ARGS=()
if [[ -n "${DATABASE_TEST_NETWORK}" ]]; then
  DATABASE_TEST_NETWORK_ARGS=(--network "${DATABASE_TEST_NETWORK}")
fi

timeout -k 30 "${DATABASE_TEST_TIMEOUT}" docker run --rm --no-healthcheck \
  --memory="${DOCKER_MEM:-8g}" --cpus="${DOCKER_CPUS:-2}" --cpu-shares=256 \
  --name "${DATABASE_TEST_CONTAINER_NAME}" "${DATABASE_TEST_NETWORK_ARGS[@]}" \
  -v "${DATABASE_TEST_PROJECT_DIR}:/app:ro" \
  -v "${DATABASE_TEST_RUN_DIR}:/out" \
  -v "${DATABASE_TEST_PROJECT_TMP_DIR}/go/mod:/usr/local/share/go/pkg/mod" \
  -v "${DATABASE_TEST_PROJECT_TMP_DIR}/go/build:/usr/local/share/go/cache" \
  -w /app -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
  -e GOMODCACHE=/usr/local/share/go/pkg/mod -e GOCACHE=/usr/local/share/go/cache \
  -e CAIRNBIN_TEST_DB_DRIVER -e CAIRNBIN_TEST_DB_URL -e CAIRNBIN_TEST_DB_TOKEN \
  -e TMPDIR=/out -e GOTMPDIR=/out/go-tmp casjaysdev/go:latest \
  go test ./src/database -run '^TestRemoteDatabaseIntegration$' -count=1 -v

printf '[PASS] Live integration checks passed for the %s database driver.\n' "${DATABASE_TEST_DRIVER}"
