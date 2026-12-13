#!/usr/bin/env bash
# @@License : MIT
set -eo pipefail

# =============================================================================
# Container Entrypoint Script - MINIMAL
# Only: set env, start services, start binary, handle signals
# Binary handles: directories, permissions, user/group, Tor, etc.
# =============================================================================

APP_NAME="cairnbin"
APP_BIN="/usr/local/bin/${APP_NAME}"

# Export environment defaults (binary reads these)
export TZ="${TZ:-America/New_York}"
export CONFIG_DIR="${CONFIG_DIR:-/config/${APP_NAME}}"
export DATA_DIR="${DATA_DIR:-/data/${APP_NAME}}"

# Track background PIDs for cleanup
declare -a PIDS=()

log() { echo "[entrypoint] $(date '+%Y-%m-%dT%H:%M:%S%z') $*"; }

# Signal handling for graceful shutdown
cleanup() {
    log "Shutdown signal received..."
    for ((i=${#PIDS[@]}-1; i>=0; i--)); do
        kill -TERM "${PIDS[i]}" 2>/dev/null || true
    done
    wait
    exit 0
}
trap cleanup SIGTERM SIGINT SIGQUIT

# =============================================================================
# Start main application
# Binary handles ALL setup: dirs, perms, user/group, Tor, etc.
# =============================================================================
log "Starting ${APP_NAME}..."

# Build flags from environment; arrays preserve arguments and prevent glob expansion.
FLAGS=(--port "${PORT:-80}")
[ "${DEBUG:-false}" = "true" ] && FLAGS+=(--debug)

# exec replaces this shell — tini becomes PID 1 parent, binary is the process
exec "$APP_BIN" --address "${LISTEN:-[::]}" "${FLAGS[@]}" "$@"
