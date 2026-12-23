#!/usr/bin/env bash
# shellcheck shell=bash
# - - - - - - - - - - - - - - - - - - - - - - - - -
##@Version           :  202612221824-git
# @@Author           :  apimgr
# @@Contact          :  https://github.com/apimgr/cairnbin/issues
# @@License          :  MIT
# @@ReadME           :  README.md
# @@Copyright        :  Copyright (c) Cairnbin contributors
# @@Created          :  Tuesday, December 22, 2026 18:24 EST
# @@File             :  database_integration.sh
# @@Description      :  Run isolated integration checks against supported remote databases
# @@Changelog        :  Add remote database integration coverage
# @@TODO             :  None
# @@Other            :  Remote service images are disposable test dependencies
# @@Resource         :  AI.md PARTS 10 and 28
# @@Terminal App     :  no
# @@sudo/root        :  no
# @@Template         :  shell/bash
# - - - - - - - - - - - - - - - - - - - - - - - - -
# shellcheck disable=SC1001,SC1003,SC2001,SC2003,SC2016,SC2031,SC2090,SC2115,SC2120,SC2155,SC2199,SC2229,SC2317,SC2329
# - - - - - - - - - - - - - - - - - - - - - - - - -
# Disposable integration coverage for supported remote SQL engines.
# Usage: bash tests/database_integration.sh
APPNAME="${0##*/}"
VERSION="202612221824-git"
SCRIPT_SRC_DIR="${BASH_SOURCE%/*}"

set -euo pipefail

DB_TEST_PROJECT_DIR="$(cd -- "${SCRIPT_SRC_DIR}/.." && pwd -P)"
DB_TEST_PROJECT_TMP="${TMPDIR:-${HOME}/.local/tmp}/apimgr/cairnbin"
DB_TEST_RUN_DIR=""
DB_TEST_SUFFIX="$(od -An -N6 -tx1 /dev/urandom | tr -d ' \n' | cut -c1-8)"
DB_TEST_PASSWORD="Aa1!$(od -An -N24 -tx1 /dev/urandom | tr -d ' \n')"
DB_TEST_CONTAINERS=()
DB_TEST_NETWORK=""
DB_TEST_ERRORS=0
DB_TEST_SKIPS=0

__cleanup() {
  local name
  for name in "${DB_TEST_CONTAINERS[@]}"; do
    timeout -k 30 600 docker rm -f -v -- "${name}" >/dev/null 2>&1 || true
  done
  if [[ -n "${DB_TEST_NETWORK}" ]]; then
    timeout -k 30 60 docker network rm -- "${DB_TEST_NETWORK}" >/dev/null 2>&1 || true
  fi
  if [[ -n "${DB_TEST_RUN_DIR}" && -d "${DB_TEST_RUN_DIR}" ]]; then
    timeout -k 30 600 rm -r -- "${DB_TEST_RUN_DIR}"
  fi
}
trap __cleanup EXIT
trap '__cleanup; exit 130' INT
trap '__cleanup; exit 143' TERM

if ! command -v docker >/dev/null 2>&1 || ! timeout -k 5 60 docker info >/dev/null 2>&1; then
  printf 'ERROR: %s requires Docker and an available daemon\n' "${APPNAME}" >&2
  exit 69
fi

printf '[INFO] %s %s starting remote database checks\n' "${APPNAME}" "${VERSION}"
mkdir -p "${DB_TEST_PROJECT_TMP}/runs" "${DB_TEST_PROJECT_TMP}/go/mod" "${DB_TEST_PROJECT_TMP}/go/build"
DB_TEST_RUN_DIR="$(mktemp -d "${DB_TEST_PROJECT_TMP}/runs/cairnbin-XXXXXX")"
DB_TEST_NETWORK_NAME="cairnbin-${DB_TEST_SUFFIX}"
timeout -k 5 60 docker network create "${DB_TEST_NETWORK_NAME}" >/dev/null
DB_TEST_NETWORK="${DB_TEST_NETWORK_NAME}"
chmod 700 -- "${DB_TEST_RUN_DIR}"

__wait_for_sql() {
  local name="$1" engine="$2" attempt
  for ((attempt = 1; attempt <= 180; attempt++)); do
    case "${engine}" in
      postgres) timeout -k 2 3 docker exec "${name}" pg_isready -U cairnbin -d cairnbin >/dev/null 2>&1 && return 0 ;;
      mysql) timeout -k 2 3 docker exec "${name}" mysqladmin ping -h 127.0.0.1 -uroot "-p${DB_TEST_PASSWORD}" >/dev/null 2>&1 && return 0 ;;
      mariadb) timeout -k 2 3 docker exec "${name}" mariadb-admin ping -h 127.0.0.1 -uroot "-p${DB_TEST_PASSWORD}" >/dev/null 2>&1 && return 0 ;;
      sqlserver) timeout -k 2 3 docker exec "${name}" bash -c 'echo > /dev/tcp/127.0.0.1/1433' >/dev/null 2>&1 && return 0 ;;
      libsql)
        sleep 10
        return 0
        ;;
    esac
    sleep 2
  done
  return 1
}

__run_engine() {
  local engine="$1" image="$2" driver="$3" url="$4" data_dir="$5"
  shift 5
  local name url_value
  local -a image_args=()
  name="cairnbin-$(od -An -N6 -tx1 /dev/urandom | tr -d ' \n' | cut -c1-8)"
  mkdir -p "${data_dir}"
  if ! timeout -k 30 300 docker pull "${image}" >/dev/null 2>&1; then
    printf '[SKIP] %s: Docker image unavailable: %s\n' "${engine}" "${image}"
    DB_TEST_SKIPS=$((DB_TEST_SKIPS + 1))
    return 0
  fi
  local -a run_args=(
    --name "${name}" --restart=no --memory=2g --cpus=2 --cpu-shares=256
    --network "${DB_TEST_NETWORK}"
  )
  case "${engine}" in
    postgres) run_args+=(--volume "${data_dir}:/var/lib/postgresql/data") ;;
    mysql) run_args+=(--volume "${data_dir}:/var/lib/mysql") ;;
    mariadb) run_args+=(--volume "${data_dir}:/var/lib/mysql") ;;
    sqlserver) run_args+=(--volume "${data_dir}:/var/opt/mssql") ;;
    libsql) run_args+=(--volume "${data_dir}:/var/lib/sqld") ;;
  esac
  chmod 700 -- "${data_dir}"
  if [[ "${engine}" == sqlserver ]]; then
    chmod 777 -- "${data_dir}"
  elif [[ "${engine}" == libsql ]]; then
    chmod 777 -- "${data_dir}"
  fi
  run_args+=("$@")
  if [[ "${engine}" == libsql ]]; then
    image_args+=(sqld --db-path /var/lib/sqld/cairnbin.sqld --http-listen-addr 0.0.0.0:8080)
  fi
  if ! timeout -k 5 60 docker create "${run_args[@]}" "${image}" "${image_args[@]}" >/dev/null; then
    printf '[FAIL] %s: service container did not start\n' "${engine}" >&2
    DB_TEST_ERRORS=$((DB_TEST_ERRORS + 1))
    return 0
  fi
  DB_TEST_CONTAINERS+=("${name}")
  if ! timeout -k 5 60 docker start "${name}" >/dev/null; then
    printf '[FAIL] %s: service container did not start\n' "${engine}" >&2
    DB_TEST_ERRORS=$((DB_TEST_ERRORS + 1))
    return 0
  fi
  if ! __wait_for_sql "${name}" "${engine}"; then
    printf '[FAIL] %s: service did not become ready\n' "${engine}" >&2
    timeout -k 5 30 docker logs "${name}" >&2 || true
    DB_TEST_ERRORS=$((DB_TEST_ERRORS + 1))
    return 0
  fi
  local service_ip
  service_ip="$(timeout -k 5 60 docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "${name}")"
  if [[ -z "${service_ip}" ]]; then
    printf '[FAIL] %s: service container has no network address\n' "${engine}" >&2
    DB_TEST_ERRORS=$((DB_TEST_ERRORS + 1))
    return 0
  fi
  if [[ "${engine}" == postgres ]]; then
    url_value="postgres:"
    url_value+="//cairnbin:"
    url_value+="${DB_TEST_PASSWORD}"
    url_value+="@${service_ip}:5432/cairnbin?sslmode=disable"
  else
    url_value="${url//__HOST__/${service_ip}}"
    url_value="${url_value//__PASSWORD__/${DB_TEST_PASSWORD}}"
  fi
  if timeout -k 30 600 docker run --rm --name "cairnbin-$(od -An -N6 -tx1 /dev/urandom | tr -d ' \n' | cut -c1-8)" \
    --no-healthcheck --network "${DB_TEST_NETWORK}" --memory=8g --cpus=2 --cpu-shares=256 \
    -v "${DB_TEST_PROJECT_DIR}:/app:ro" \
    -v "${DB_TEST_PROJECT_TMP}/go/mod:/usr/local/share/go/pkg/mod" \
    -v "${DB_TEST_PROJECT_TMP}/go/build:/usr/local/share/go/cache" \
    -w /app -e GOMODCACHE=/usr/local/share/go/pkg/mod -e GOCACHE=/usr/local/share/go/cache \
    -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
    -e "CAIRNBIN_TEST_DB_DRIVER=${driver}" -e "CAIRNBIN_TEST_DB_URL=${url_value}" \
    casjaysdev/go:latest go test ./src/database -run '^TestRemoteDatabaseIntegration$' -count=1; then
    printf '[PASS] %s remote database integration\n' "${engine}"
  else
    printf '[FAIL] %s remote database integration\n' "${engine}" >&2
    timeout -k 5 30 docker logs "${name}" >&2 || true
    DB_TEST_ERRORS=$((DB_TEST_ERRORS + 1))
  fi
}

__run_engine postgres postgres:17-alpine pgx \
  '' \
  "${DB_TEST_RUN_DIR}/postgres" \
  --env POSTGRES_USER=cairnbin --env "POSTGRES_PASSWORD=${DB_TEST_PASSWORD}" --env POSTGRES_DB=cairnbin
__run_engine mysql mysql:8 mysql \
  'cairnbin:__PASSWORD__@tcp(__HOST__:3306)/cairnbin?parseTime=true' \
  "${DB_TEST_RUN_DIR}/mysql" \
  --env "MYSQL_ROOT_PASSWORD=${DB_TEST_PASSWORD}" --env MYSQL_DATABASE=cairnbin \
  --env MYSQL_USER=cairnbin --env "MYSQL_PASSWORD=${DB_TEST_PASSWORD}"
__run_engine mariadb mariadb:11 mysql \
  'cairnbin:__PASSWORD__@tcp(__HOST__:3306)/cairnbin?parseTime=true' \
  "${DB_TEST_RUN_DIR}/mariadb" \
  --env "MARIADB_ROOT_PASSWORD=${DB_TEST_PASSWORD}" --env MARIADB_DATABASE=cairnbin \
  --env MARIADB_USER=cairnbin --env "MARIADB_PASSWORD=${DB_TEST_PASSWORD}"
__run_engine sqlserver mcr.microsoft.com/mssql/server:2022-latest sqlserver \
  'sqlserver://sa:__PASSWORD__@__HOST__:1433?database=master&encrypt=disable' \
  "${DB_TEST_RUN_DIR}/sqlserver" \
  --env ACCEPT_EULA=Y --env "MSSQL_SA_PASSWORD=${DB_TEST_PASSWORD}"
__run_engine libsql ghcr.io/tursodatabase/libsql-server:latest libsql \
  'http://__HOST__:8080' "${DB_TEST_RUN_DIR}/libsql"

printf '[INFO] skipped engines: %d\n' "${DB_TEST_SKIPS}"
if [[ "${DB_TEST_ERRORS}" -gt 0 ]]; then
  printf '[FAIL] remote database integration failures: %d\n' "${DB_TEST_ERRORS}" >&2
  exit 1
fi
if [[ "${DB_TEST_SKIPS}" -gt 0 ]]; then
  printf '[ERROR] integration coverage is incomplete because one or more engine images were unavailable\n' >&2
  exit 69
fi

# - - - - - - - - - - - - - - - - - - - - - - - - -
# ex: ts=2 sw=2 et filetype=sh
