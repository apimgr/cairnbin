#!/bin/bash
# @@License : MIT
# Verify shipped dependencies use compatible licenses.
# Requires go-licenses, pre-installed in casjaysdev/go:latest; never install inline.
# Run inside Docker: docker run --rm -v "$PWD":/app -w /app casjaysdev/go:latest bash scripts/verify-licenses.sh

set -eo pipefail

echo "Checking for incompatible licenses..."

command -v go-licenses >/dev/null 2>&1 || {
  echo "ERROR: go-licenses not found — run inside casjaysdev/go:latest" >&2
  exit 69
}

echo "Scanning shipped dependencies..."
mapfile -t IGNORE_ARGS < <(awk 'NF && $1 !~ /^#/ { printf "--ignore\n%s\n", $1 }' .github/license-overrides.txt 2>/dev/null || true)
licenses=$(go-licenses csv ./src/... "${IGNORE_ARGS[@]}")
OVERRIDE_REPORT=$(awk 'NF && $1 !~ /^#/ { print $1 "," $2 }' .github/license-overrides.txt 2>/dev/null || true)
if [ -n "$OVERRIDE_REPORT" ]; then
  licenses+=$'\n'"$OVERRIDE_REPORT"
fi

approved=$(awk 'NF && $1 !~ /^#/ { print $1 }' .github/license-exceptions.txt 2>/dev/null || true)
denied=$(printf '%s\n' "$licenses" | APPROVED="$approved" awk -F, 'BEGIN { n = split(ENVIRON["APPROVED"], a, "\n"); for (i = 1; i <= n; i++) ok[a[i]] = 1 } $NF ~ /^(AGPL|GPL-2\.0|SSPL|BUSL|OpenSSL|BSD-4-Clause|Commons)/ && !($1 in ok)')
if [ -n "$denied" ]; then
  printf '%s\n' "$denied" >&2
  echo "ERROR: dependency license not allowed by the licensing policy!" >&2
  exit 1
fi

echo "✓ All licenses are compatible"

PROJECT_ORG=$(sed -n 's/^project_org:[[:space:]]*//p' IDEA.md | head -n1 | tr -d '[:space:]')
INTERNAL_NAME=$(sed -n 's/^internal_name:[[:space:]]*//p' IDEA.md | head -n1 | tr -d '[:space:]')
TMP_ROOT="${TMPDIR:-${HOME}/.local/tmp}"
PROJECT_TMP_DIR="${TMP_ROOT}/${PROJECT_ORG}/${INTERNAL_NAME}"
RUNS_DIR="${PROJECT_TMP_DIR}/runs"
mkdir -p -- "$RUNS_DIR"
LICDIR=$(mktemp -d "${RUNS_DIR}/${INTERNAL_NAME}-XXXXXX")
trap 'rm -rf "$LICDIR"' EXIT
printf '%s\n' "$licenses" >"$LICDIR/licenses.csv"
go-licenses save ./src/... "${IGNORE_ARGS[@]}" --save_path="$LICDIR/third_party_licenses"

echo "✓ License report generated:"
cat "$LICDIR/licenses.csv"
echo ""
echo "Next steps:"
echo "1. Review the report above"
echo "2. Update LICENSE.md with any new dependencies (this report is deleted when the script exits)"
