#!/usr/bin/env bash
# @@License : MIT
# tests/e2e.sh — Browser E2E test runner for cairnbin (PART 28).
# Builds the local image, brings it up via docker/docker-compose.test.yml
# (copied to a temp dir, never run from the project tree), then runs the
# `e2e`-tagged Go test package (tests/e2e/) against it inside a Docker
# container carrying the toolchain image plus a headless Chromium sidecar.
#
# This is a manual/on-demand runner — it is never part of `make test` and
# never part of the pre-commit gate (tests/e2e/*_test.go are compiled only
# behind the `e2e` build tag).
#
# Three Mandatory Tiers exercised by the Go test package:
#   Tier 1 — SSR:        plain net/http, no browser (works today)
#   Tier 2 — No-JS:      chromedp with script execution disabled
#   Tier 3 — Full browser: chromedp with JS on, zero console errors
#
# Tiers 2/3 connect to the headless-shell service in the test compose stack.
#
# Usage: bash tests/e2e.sh
# Set E2E_TEST_REGEX to run a selected Go test instead of the full suite.

set -euo pipefail

# ── Variables ────────────────────────────────────────────────────────────────
E2E_SCRIPT_NAME="$(basename -- "$0")"
E2E_PROJECT_DIR="$(cd -- "$(dirname -- "$0")/.." && pwd -P)"
E2E_PROJECT_ORG="$(awk -F': *' '$1 == "project_org" { print $2; exit }' "${E2E_PROJECT_DIR}/IDEA.md")"
E2E_INTERNAL_NAME="$(awk -F': *' '$1 == "internal_name" { print $2; exit }' "${E2E_PROJECT_DIR}/IDEA.md")"
E2E_PROJECT_NAME="$(awk -F': *' '$1 == "project_name" { print $2; exit }' "${E2E_PROJECT_DIR}/IDEA.md")"
E2E_TMP_ROOT="${TMPDIR:-$HOME/.local/tmp}"
E2E_PROJECT_TMP_DIR="${E2E_TMP_ROOT}/${E2E_PROJECT_ORG}/${E2E_INTERNAL_NAME}"
E2E_IMAGE_NAME="${E2E_PROJECT_NAME}:e2e-$$"
E2E_DOCKER_TIMEOUT="${DOCKER_TIMEOUT:-3600}"
E2E_DOCKER_MEM="${DOCKER_MEM:-8g}"
E2E_DOCKER_CPUS="${DOCKER_CPUS:-2}"
E2E_DOCKER_CPU_SHARES="${DOCKER_CPU_SHARES:-256}"
E2E_RUN_SUFFIX="$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')"
E2E_COMPOSE_PROJECT="${E2E_PROJECT_NAME}-${E2E_RUN_SUFFIX}"
TEST_RUN_NAME="${E2E_COMPOSE_PROJECT}"
export TEST_RUN_NAME
E2E_CONTAINER_NAME="${E2E_PROJECT_NAME}-app-${E2E_RUN_SUFFIX}"
E2E_CACHE_CONTAINER_NAME="${E2E_PROJECT_NAME}-cache-${E2E_RUN_SUFFIX}"
E2E_BROWSER_CONTAINER_NAME="${E2E_PROJECT_NAME}-browser-${E2E_RUN_SUFFIX}"
E2E_RUNNER_CONTAINER_NAME="${E2E_PROJECT_NAME}-runner-${E2E_RUN_SUFFIX}"
export E2E_CONTAINER_NAME E2E_CACHE_CONTAINER_NAME E2E_BROWSER_CONTAINER_NAME
E2E_PORT="80"
TEST_HOST_PORT=""
E2E_BASE_URL=""
E2E_BROWSER_URL=""
E2E_SERVER_IP=""
E2E_TEMP_DIR=""
E2E_ARTIFACT_DIR=""
E2E_ERRORS=0
E2E_TEST_PID=""
E2E_TEST_REGEX="${E2E_TEST_REGEX:-}"

if [[ -z "${E2E_PROJECT_ORG}" || -z "${E2E_INTERNAL_NAME}" || -z "${E2E_PROJECT_NAME}" ]]; then
  printf '[FAIL] project_org, internal_name, and project_name must be set in IDEA.md\n' >&2
  exit 1
fi

# ── Helpers ──────────────────────────────────────────────────────────────────
__pass() { printf "[PASS] %s\n" "$*"; }
__fail() {
  printf "[FAIL] %s\n" "$*" >&2
  E2E_ERRORS=$((E2E_ERRORS + 1))
}
__info() { printf "[INFO] %s\n" "$*"; }

# shellcheck disable=SC2329 # Called indirectly by the EXIT/INT/TERM trap.
__cleanup() {
  if [[ -n "${E2E_TEST_PID}" ]] && kill -0 "${E2E_TEST_PID}" 2>/dev/null; then
    kill "${E2E_TEST_PID}" 2>/dev/null || true
    wait "${E2E_TEST_PID}" 2>/dev/null || true
  fi
  timeout -k 5 20 docker stop --time 10 "${E2E_RUNNER_CONTAINER_NAME}" >/dev/null 2>&1 || true
  if [[ -n "${E2E_TEMP_DIR}" && -d "${E2E_TEMP_DIR}" ]]; then
    (cd -- "${E2E_TEMP_DIR}" && timeout -k 5 120 docker compose -p "${E2E_COMPOSE_PROJECT}" down -v --remove-orphans >/dev/null 2>&1 || true)
    if [[ "${E2E_ERRORS}" -gt 0 && -n "${E2E_ARTIFACT_DIR}" && -d "${E2E_ARTIFACT_DIR}" ]]; then
      if [[ -f "${E2E_TEMP_DIR}/e2e.log" ]]; then
        cp -- "${E2E_TEMP_DIR}/e2e.log" "${E2E_ARTIFACT_DIR}/e2e.log"
      fi
      local preserved_run
      preserved_run="$(mktemp -d "${E2E_PROJECT_TMP_DIR}/runs/${E2E_INTERNAL_NAME}-XXXXXX")"
      mkdir -p "${preserved_run}/artifacts"
      cp -a -- "${E2E_ARTIFACT_DIR}/." "${preserved_run}/artifacts/"
      __info "Failure artifacts preserved at ${preserved_run}/artifacts"
    fi
    \rm -rf -- "${E2E_TEMP_DIR}"
  fi
  timeout -k 5 60 docker rmi -f "${E2E_IMAGE_NAME}" >/dev/null 2>&1 || true
}
trap "__cleanup" EXIT INT TERM

if [[ "$#" -gt 0 ]]; then
  printf 'Usage: bash tests/e2e.sh\n' >&2
  exit 2
fi

command -v docker >/dev/null 2>&1 || {
  __fail "docker not found — required for ${E2E_SCRIPT_NAME}"
  exit 1
}

TEST_HOST_PORT="$(
  python3 - <<'PY'
import random
import socket

for _ in range(1000):
    candidate = random.randrange(64000, 65000)
    probe = socket.socket()
    try:
        probe.bind(("", candidate))
    except OSError:
        probe.close()
        continue
    probe.close()
    print(candidate)
    break
else:
    raise SystemExit("no free host port found in 64000-64999")
PY
)" || {
  __fail "could not select a free test host port"
  exit 1
}
export TEST_HOST_PORT

# ── Temp dir (mandated pattern) ─────────────────────────────────────────────
mkdir -p "${E2E_PROJECT_TMP_DIR}/runs"
mkdir -p "${E2E_PROJECT_TMP_DIR}/go/mod" "${E2E_PROJECT_TMP_DIR}/go/build"
E2E_TEMP_DIR="$(mktemp -d "${E2E_PROJECT_TMP_DIR}/runs/${E2E_INTERNAL_NAME}-XXXXXX")"
mkdir -p "${E2E_TEMP_DIR}/volumes/config" "${E2E_TEMP_DIR}/volumes/data"
mkdir -p "${E2E_TEMP_DIR}/volumes/config/${E2E_INTERNAL_NAME}"
mkdir -p "${E2E_TEMP_DIR}/ready"
E2E_ARTIFACT_DIR="${E2E_TEMP_DIR}/artifacts"
mkdir -p "${E2E_ARTIFACT_DIR}"
chmod 700 "${E2E_ARTIFACT_DIR}"
cat >"${E2E_TEMP_DIR}/volumes/config/${E2E_INTERNAL_NAME}/server.yml" <<'EOF'
server:
  rate_limit:
    read:
      requests: 10000
      window: 60
    write:
      requests: 1000
      window: 60
    global_burst: 20000
  token: adm_e2eabcdefghijklmnopqrstuvwxyzABC
  geoip:
    enabled: true
    databases:
      asn: true
      country: true
      city: true
  tor:
    binary: /__cairnbin_e2e__/tor
  security:
    blocklists:
      enabled: true
      extra_sources:
        - id: e2e_blocklist
          type: ip
          url: http://cairnbin-e2e-runner:64980/blocklist
  contact:
    admin:
      email: e2e-admin@example.test
notify:
  email:
    smtp_host: cairnbin-e2e-runner
    smtp_port: 64981
    smtp_tls: none
    events_scheduler_error: true
data:
  cve:
    source: http://cairnbin-e2e-runner:64980/cve
EOF
chmod 600 "${E2E_TEMP_DIR}/volumes/config/cairnbin/server.yml"
__info "Temp dir: ${E2E_TEMP_DIR}"

__info "Preparing the shared project Go caches..."
timeout -k 30 "${E2E_DOCKER_TIMEOUT}" docker run --rm --no-healthcheck \
  --memory="${E2E_DOCKER_MEM}" --cpus="${E2E_DOCKER_CPUS}" --cpu-shares="${E2E_DOCKER_CPU_SHARES}" \
  --name "${E2E_PROJECT_NAME}-e2e-deps-${E2E_RUN_SUFFIX}" \
  -v "${E2E_PROJECT_DIR}:/app" \
  -v "${E2E_PROJECT_TMP_DIR}/go/mod:/go/pkg/mod" \
  -v "${E2E_PROJECT_TMP_DIR}/go/build:/go/build-cache" \
  -w /app -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
  -e GOMODCACHE=/go/pkg/mod -e GOCACHE=/go/build-cache \
  casjaysdev/go:latest go mod download

# ── Build local image ───────────────────────────────────────────────────────
__info "Building local image ${E2E_IMAGE_NAME}..."
timeout -k 30 "${E2E_DOCKER_TIMEOUT}" docker build --build-arg BUILD_TAGS=e2e -f "${E2E_PROJECT_DIR}/docker/Dockerfile" -t "${E2E_IMAGE_NAME}" "${E2E_PROJECT_DIR}"

# ── Bring up the stack from the mandated test compose file ────────────────
cp -- "${E2E_PROJECT_DIR}/docker/docker-compose.test.yml" "${E2E_TEMP_DIR}/docker-compose.yml"
sed -i.bak \
  -e "s|image: .*${E2E_PROJECT_NAME}.*|image: ${E2E_IMAGE_NAME}|" \
  -e 's|pull_policy: always|pull_policy: missing|' \
  -e '/^  cairnbin:$/,/^    external: false$/ { /^    external: false$/a\
    internal: true
    }' \
  "${E2E_TEMP_DIR}/docker-compose.yml" 2>/dev/null || true
\rm -f -- "${E2E_TEMP_DIR}/docker-compose.yml.bak"

(
  cd -- "${E2E_TEMP_DIR}"
  timeout -k 5 180 docker compose -p "${E2E_COMPOSE_PROJECT}" up -d cairnbin-cache
)

# Start the Go integration runner first so its local HTTP and SMTP doubles are
# resolvable when the app performs its startup SMTP probe.
__info "Starting the E2E runner and waiting for its local fixtures..."
E2E_BROWSER_URL="http://cairnbin:9222"
(
  cd -- "${E2E_PROJECT_DIR}"
  E2E_GO_TEST_ARGS=()
  if [[ -n "${E2E_TEST_REGEX}" ]]; then
    E2E_GO_TEST_ARGS=(-run "${E2E_TEST_REGEX}")
  fi
  timeout -k 30 "${E2E_DOCKER_TIMEOUT}" bash "${HOME}/.codex/hooks/test-lint-run.sh" test -- docker run --rm --no-healthcheck \
    --memory="${E2E_DOCKER_MEM}" --cpus="${E2E_DOCKER_CPUS}" --cpu-shares="${E2E_DOCKER_CPU_SHARES}" \
    --name "${E2E_RUNNER_CONTAINER_NAME}" --network "${TEST_RUN_NAME}" \
    --label=cairnbin.e2e.runner=true --label="cairnbin.e2e.run=${TEST_RUN_NAME}" \
    --network-alias=cairnbin-e2e-runner \
    -v "${E2E_PROJECT_DIR}:/app" \
    -v "${E2E_PROJECT_TMP_DIR}/go/mod:/go/pkg/mod" \
    -v "${E2E_PROJECT_TMP_DIR}/go/build:/go/build-cache" \
    -v "${E2E_TEMP_DIR}/ready:/e2e" -v "${E2E_ARTIFACT_DIR}:/artifacts" \
    -w /app -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
    -e GOMODCACHE=/go/pkg/mod -e GOCACHE=/go/build-cache \
    -e E2E_PROJECT_ORG="${E2E_PROJECT_ORG}" -e E2E_INTERNAL_NAME="${E2E_INTERNAL_NAME}" \
    -e E2E_READY_FILE=/e2e/ready -e E2E_SERVER_IP_FILE=/e2e/server-ip \
    -e CAIRNBIN_E2E_UPDATE_API_URL=http://cairnbin-e2e-runner:64980/update \
    -e E2E_BROWSER_URL="${E2E_BROWSER_URL}" -e E2E_ARTIFACT_DIR=/artifacts \
    casjaysdev/go:latest go test -tags e2e -count=1 "${E2E_GO_TEST_ARGS[@]}" ./tests/e2e/...
) >"${E2E_TEMP_DIR}/e2e.log" 2>&1 &
E2E_TEST_PID=$!
E2E_FIXTURES_READY=false
for _ in $(seq 1 240); do
  if [[ -f "${E2E_TEMP_DIR}/ready/ready" ]]; then
    E2E_FIXTURES_READY=true
    break
  fi
  if ! kill -0 "${E2E_TEST_PID}" 2>/dev/null; then
    break
  fi
  sleep 0.5
done
if [[ "${E2E_FIXTURES_READY}" != true ]]; then
  __fail "E2E integration fixtures did not start"
  cat "${E2E_TEMP_DIR}/e2e.log" >&2 || true
  exit 1
fi

(
  cd -- "${E2E_TEMP_DIR}"
  timeout -k 5 180 docker compose -p "${E2E_COMPOSE_PROJECT}" up -d cairnbin
)
(
  cd -- "${E2E_TEMP_DIR}"
  timeout -k 5 180 docker compose -p "${E2E_COMPOSE_PROJECT}" up -d cairnbin-e2e-browser
)
E2E_SERVER_IP="$(timeout -k 5 20 docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "${E2E_CONTAINER_NAME}")"
if [[ -z "${E2E_SERVER_IP}" ]]; then
  __fail "could not resolve the server address"
  exit 1
fi
E2E_BASE_URL="http://${E2E_SERVER_IP}:${E2E_PORT}"
printf '%s\n' "${E2E_SERVER_IP}" >"${E2E_TEMP_DIR}/ready/server-ip"

__info "Waiting for ${E2E_BASE_URL}/server/healthz..."
E2E_READY=false
for _ in $(seq 1 30); do
  if timeout -k 2 4 docker exec "${E2E_CONTAINER_NAME}" curl -q -LSs --max-time 2 -o /dev/null -w '%{http_code}' "http://127.0.0.1:${E2E_PORT}/server/healthz" 2>/dev/null | grep '^200$' >/dev/null; then
    E2E_READY=true
    break
  fi
  sleep 2
done
if [[ "${E2E_READY}" != true ]]; then
  __fail "server did not become healthy"
  timeout -k 5 20 docker logs "${E2E_CONTAINER_NAME}" >"${E2E_ARTIFACT_DIR}/server.log" 2>&1 || true
  timeout -k 5 20 docker logs "${E2E_BROWSER_CONTAINER_NAME}" >"${E2E_ARTIFACT_DIR}/browser.log" 2>&1 || true
  exit 1
fi

E2E_BROWSER_READY=false
for _ in $(seq 1 30); do
  if timeout -k 2 4 docker exec "${E2E_CONTAINER_NAME}" curl -q -LSs --max-time 2 -o /dev/null "http://127.0.0.1:9222/json/version" 2>/dev/null; then
    E2E_BROWSER_READY=true
    break
  fi
  sleep 1
done
if [[ "${E2E_BROWSER_READY}" != true ]]; then
  __fail "headless browser did not become ready"
  timeout -k 5 20 docker logs "${E2E_BROWSER_CONTAINER_NAME}" >"${E2E_ARTIFACT_DIR}/browser.log" 2>&1 || true
  exit 1
fi

# ── Tiers 1–3 (SSR, no-JS browser, full browser) ─────────────────────────
__info "Running all browser E2E tiers..."
if wait "${E2E_TEST_PID}"; then
  __pass "E2E tiers 1–3"
else
  __fail "E2E tiers 1–3"
  timeout -k 5 20 docker logs "${E2E_CONTAINER_NAME}" >"${E2E_ARTIFACT_DIR}/server.log" 2>&1 || true
  timeout -k 5 20 docker logs "${E2E_BROWSER_CONTAINER_NAME}" >"${E2E_ARTIFACT_DIR}/browser.log" 2>&1 || true
fi
E2E_TEST_PID=""
cat "${E2E_TEMP_DIR}/e2e.log"

if [[ "${E2E_ERRORS}" -gt 0 ]]; then
  __fail "${E2E_ERRORS} e2e failure(s)"
  exit 1
fi

__pass "e2e run complete"
exit 0
