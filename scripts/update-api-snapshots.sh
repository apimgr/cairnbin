#!/usr/bin/env bash
set -euo pipefail

API_SNAPSHOT_PROJECT_ORG="${PROJECT_ORG:-apimgr}"
API_SNAPSHOT_INTERNAL_NAME="${INTERNAL_NAME:-cairnbin}"
API_SNAPSHOT_TMP_ROOT="${TMPDIR:-$HOME/.local/tmp}"
API_SNAPSHOT_PROJECT_TMP_DIR="${PROJECT_TMP_DIR:-$API_SNAPSHOT_TMP_ROOT/$API_SNAPSHOT_PROJECT_ORG/$API_SNAPSHOT_INTERNAL_NAME}"
export PROJECT_TMP_DIR="$API_SNAPSHOT_PROJECT_TMP_DIR"
mkdir -p "$API_SNAPSHOT_PROJECT_TMP_DIR/runs"
API_SNAPSHOT_RUN_DIR="$(mktemp -d "$API_SNAPSHOT_PROJECT_TMP_DIR/runs/$API_SNAPSHOT_INTERNAL_NAME-XXXXXX")"
trap 'rm -r -- "$API_SNAPSHOT_RUN_DIR"' EXIT INT TERM
API_SNAPSHOT_CANDIDATE_DIR="$API_SNAPSHOT_RUN_DIR/generated-api"

go run ./src/tools/apisnapshot -output "$API_SNAPSHOT_CANDIDATE_DIR"
cp -- "$API_SNAPSHOT_CANDIDATE_DIR/openapi.json" src/swagger/openapi.json
cp -- "$API_SNAPSHOT_CANDIDATE_DIR/schema.graphql" src/graphql/schema.graphql
chmod 0644 src/swagger/openapi.json src/graphql/schema.graphql
