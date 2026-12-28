#!/bin/sh
# @@License : MIT
# Verify the shipped Docker image contract and Tor bootstrap health.
# Usage: sh tests/image_check.sh IMAGE
set -eu

IMAGE_CHECK_PROJECT_DIR="$(cd -- "$(dirname -- "$0")/.." && pwd -P)"
IMAGE_CHECK_PROJECT_NAME="$(awk -F': *' '$1 == "project_name" { print $2; exit }' "${IMAGE_CHECK_PROJECT_DIR}/IDEA.md")"
IMAGE_CHECK_PROJECT_ORG="$(awk -F': *' '$1 == "project_org" { print $2; exit }' "${IMAGE_CHECK_PROJECT_DIR}/IDEA.md")"
IMAGE_CHECK_INTERNAL_NAME="$(awk -F': *' '$1 == "internal_name" { print $2; exit }' "${IMAGE_CHECK_PROJECT_DIR}/IDEA.md")"
IMAGE_CHECK_TMP_ROOT="${TMPDIR:-${HOME}/.local/tmp}"
IMAGE_CHECK_PROJECT_TMP_DIR="${IMAGE_CHECK_TMP_ROOT}/${IMAGE_CHECK_PROJECT_ORG}/${IMAGE_CHECK_INTERNAL_NAME}"
IMAGE_CHECK_TIMEOUT="${TOR_BOOTSTRAP_TIMEOUT:-180}"
IMAGE_CHECK_RUN_TIMEOUT="${DOCKER_TIMEOUT:-3600}"
IMAGE_CHECK_MEM="${DOCKER_MEM:-8g}"
IMAGE_CHECK_CPUS="${DOCKER_CPUS:-2}"
IMAGE_CHECK_HOST_UID="$(id -u)"
IMAGE_CHECK_HOST_GID="$(id -g)"
IMAGE_CHECK_CONTAINER=""
IMAGE_CHECK_NETWORK=""
IMAGE_CHECK_RUN_DIR=""
IMAGE_CHECK_IMAGE=""
IMAGE_CHECK_SUFFIX="$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')"
IMAGE_CHECK_NAME="${IMAGE_CHECK_PROJECT_NAME}-${IMAGE_CHECK_SUFFIX}"
IMAGE_CHECK_CONTRACT_NAME="${IMAGE_CHECK_PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')"
IMAGE_CHECK_CLEANUP_NAME="${IMAGE_CHECK_PROJECT_NAME}-$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')"
case "${IMAGE_CHECK_TIMEOUT}" in
  '' | *[!0-9]*)
    printf 'TOR_BOOTSTRAP_TIMEOUT must be an integer number of seconds\n' >&2
    exit 2
    ;;
esac
[ "${IMAGE_CHECK_TIMEOUT}" -gt 0 ] || {
  printf 'TOR_BOOTSTRAP_TIMEOUT must be greater than zero\n' >&2
  exit 2
}

# shellcheck disable=SC2329 # Invoked by the EXIT and signal traps below.
__cleanup() {
  if [ -n "${IMAGE_CHECK_CONTAINER}" ]; then
    timeout -k 30 60 docker stop --time 10 "${IMAGE_CHECK_CONTAINER}" >/dev/null 2>&1 || true
    timeout -k 30 60 docker rm -v -- "${IMAGE_CHECK_CONTAINER}" >/dev/null 2>&1 || true
    IMAGE_CHECK_CONTAINER=""
  fi
  if [ -n "${IMAGE_CHECK_NETWORK}" ]; then
    timeout -k 5 60 docker network rm -- "${IMAGE_CHECK_NETWORK}" >/dev/null 2>&1 || true
    IMAGE_CHECK_NETWORK=""
  fi
  if [ -n "${IMAGE_CHECK_RUN_DIR}" ] && [ -d "${IMAGE_CHECK_RUN_DIR}" ]; then
    if [ -n "${IMAGE_CHECK_IMAGE}" ]; then
      # The command is evaluated inside the image container.
      # shellcheck disable=SC2016
      timeout -k 5 60 docker run --rm --no-healthcheck --user 0:0 \
        --memory="${IMAGE_CHECK_MEM}" --cpus="${IMAGE_CHECK_CPUS}" --cpu-shares=256 \
        --network none --name "${IMAGE_CHECK_CLEANUP_NAME}" \
        --volume "${IMAGE_CHECK_RUN_DIR}/volumes/config/${IMAGE_CHECK_INTERNAL_NAME}:/config/${IMAGE_CHECK_INTERNAL_NAME}" \
        --volume "${IMAGE_CHECK_RUN_DIR}/volumes/data/${IMAGE_CHECK_INTERNAL_NAME}:/data/${IMAGE_CHECK_INTERNAL_NAME}" \
        --entrypoint sh "${IMAGE_CHECK_IMAGE}" -c \
        'set -eu; chown -R "$1:$2" "/config/$3" "/data/$3"; chmod -R u+rwX "/config/$3" "/data/$3"' \
        sh "${IMAGE_CHECK_HOST_UID}" "${IMAGE_CHECK_HOST_GID}" "${IMAGE_CHECK_INTERNAL_NAME}" >/dev/null 2>&1 || true
    fi
    rm -r -- "${IMAGE_CHECK_RUN_DIR}"
    IMAGE_CHECK_RUN_DIR=""
  fi
}
trap __cleanup EXIT
trap '__cleanup; exit 129' HUP
trap '__cleanup; exit 130' INT
trap '__cleanup; exit 143' TERM

if [ "$#" -ne 1 ] || [ -z "$1" ]; then
  printf 'Usage: sh tests/image_check.sh IMAGE\n' >&2
  exit 2
fi
if ! command -v docker >/dev/null 2>&1; then
  printf 'docker is required for the image check\n' >&2
  exit 69
fi
if ! timeout -k 5 60 docker info >/dev/null 2>&1; then
  printf 'Docker daemon is unavailable for the image check\n' >&2
  exit 69
fi

IMAGE_CHECK_IMAGE="$1"
mkdir -p "${IMAGE_CHECK_PROJECT_TMP_DIR}/runs"
IMAGE_CHECK_RUN_DIR="$(mktemp -d "${IMAGE_CHECK_PROJECT_TMP_DIR}/runs/${IMAGE_CHECK_INTERNAL_NAME}-XXXXXX")"
mkdir -p \
  "${IMAGE_CHECK_RUN_DIR}/volumes/config/${IMAGE_CHECK_INTERNAL_NAME}" \
  "${IMAGE_CHECK_RUN_DIR}/volumes/data/${IMAGE_CHECK_INTERNAL_NAME}"
IMAGE_CHECK_NETWORK="${IMAGE_CHECK_PROJECT_NAME}-${IMAGE_CHECK_SUFFIX}"
timeout -k 5 60 docker network create "${IMAGE_CHECK_NETWORK}" >/dev/null
# The single-quoted command is evaluated inside the image container.
# shellcheck disable=SC2016
timeout -k 30 "${IMAGE_CHECK_RUN_TIMEOUT}" docker run --rm --no-healthcheck \
  --memory="${IMAGE_CHECK_MEM}" --cpus="${IMAGE_CHECK_CPUS}" --cpu-shares=256 \
  --name "${IMAGE_CHECK_CONTRACT_NAME}" --network "${IMAGE_CHECK_NETWORK}" \
  --entrypoint sh "${IMAGE_CHECK_IMAGE}" -c \
  'for c in bash curl tor i2pd tini; do command -v "$c" || exit 1; done'

IMAGE_CHECK_CONTAINER="${IMAGE_CHECK_NAME}"
# The command is evaluated inside the image container.
# shellcheck disable=SC2016
timeout -k 30 "${IMAGE_CHECK_RUN_TIMEOUT}" docker run --user 0:0 --no-healthcheck \
  --memory="${IMAGE_CHECK_MEM}" --cpus="${IMAGE_CHECK_CPUS}" --cpu-shares=256 \
  --detach --name "${IMAGE_CHECK_CONTAINER}" --network "${IMAGE_CHECK_NETWORK}" \
  --volume "${IMAGE_CHECK_RUN_DIR}/volumes/config/${IMAGE_CHECK_INTERNAL_NAME}:/config/${IMAGE_CHECK_INTERNAL_NAME}" \
  --volume "${IMAGE_CHECK_RUN_DIR}/volumes/data/${IMAGE_CHECK_INTERNAL_NAME}:/data/${IMAGE_CHECK_INTERNAL_NAME}" \
  --entrypoint sh "${IMAGE_CHECK_IMAGE}" -c \
  'set -eu; chown "$1:899" "/config/$2" "/data/$2"; chmod 0770 "/config/$2" "/data/$2"; exec /usr/local/bin/entrypoint.sh' \
  sh "${IMAGE_CHECK_HOST_UID}" "${IMAGE_CHECK_INTERNAL_NAME}" >/dev/null
IMAGE_CHECK_STARTED="$(date +%s)"
IMAGE_CHECK_DEADLINE=$((IMAGE_CHECK_STARTED + IMAGE_CHECK_TIMEOUT))
IMAGE_CHECK_TOR_STATUS="starting"

while [ "$(date +%s)" -lt "${IMAGE_CHECK_DEADLINE}" ]; do
  if ! timeout -k 5 10 docker inspect -f '{{.State.Running}}' "${IMAGE_CHECK_CONTAINER}" 2>/dev/null | grep -x true >/dev/null; then
    timeout -k 5 30 docker logs "${IMAGE_CHECK_CONTAINER}" >&2 || true
    printf 'image container exited before health became available\n' >&2
    exit 1
  fi
  IMAGE_CHECK_HEALTH="$(timeout -k 5 10 docker exec "${IMAGE_CHECK_CONTAINER}" curl -q -LSsf --connect-timeout 2 --max-time 4 -H 'Accept: application/json' http://127.0.0.1/api/v1/server/healthz 2>/dev/null || true)"
  if [ -n "${IMAGE_CHECK_HEALTH}" ]; then
    IMAGE_CHECK_TOR_STATUS="$(printf '%s\n' "${IMAGE_CHECK_HEALTH}" | tr '\n' ' ' | sed -n 's/.*"tor"[[:space:]]*:[[:space:]]*{[^}]*"status"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"
    [ -n "${IMAGE_CHECK_TOR_STATUS}" ] || IMAGE_CHECK_TOR_STATUS="error"
    case "${IMAGE_CHECK_TOR_STATUS}" in
      healthy)
        printf 'Image contract and Tor health check passed for %s\n' "${IMAGE_CHECK_IMAGE}"
        exit 0
        ;;
      error)
        printf 'Tor health returned an error for %s\n' "${IMAGE_CHECK_IMAGE}" >&2
        exit 1
        ;;
    esac
  fi
  sleep 2
done

if [ "${REQUIRE_OVERLAY:-0}" = "1" ]; then
  printf 'Tor did not become healthy within %s seconds (last status: %s)\n' "${IMAGE_CHECK_TIMEOUT}" "${IMAGE_CHECK_TOR_STATUS}" >&2
  exit 1
fi
case "${IMAGE_CHECK_TOR_STATUS}" in
  starting | unavailable)
    printf 'SKIP: no outbound network (Tor status: %s)\n' "${IMAGE_CHECK_TOR_STATUS}" >&2
    exit 0
    ;;
  *)
    printf 'Tor did not reach an acceptable health status (last status: %s)\n' "${IMAGE_CHECK_TOR_STATUS}" >&2
    exit 1
    ;;
esac
