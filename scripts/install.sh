#!/usr/bin/env bash
# @@License : MIT
# install.sh — installs cairnbin binary to /usr/local/bin
# Usage: curl -q -LSsf https://github.com/apimgr/cairnbin/raw/main/scripts/install.sh | bash
set -euo pipefail

REPO="apimgr/cairnbin"
BINARY="cairnbin"
INSTALL_DIR="${INSTALL_DIR:-/usr/local/bin}"

detect_platform() {
    local os arch
    os="$(uname -s | tr '[:upper:]' '[:lower:]')"
    arch="$(uname -m)"
    case "${arch}" in
        x86_64)  arch="amd64" ;;
        aarch64) arch="arm64" ;;
        arm64)   arch="arm64" ;;
        *)       echo "Unsupported architecture: ${arch}" >&2; exit 1 ;;
    esac
    echo "${os}-${arch}"
}

PLATFORM="$(detect_platform)"
VERSION="${VERSION:-$(curl -q -LSsf "https://api.github.com/repos/${REPO}/releases/latest" | grep '"tag_name"' | cut -d'"' -f4)}"
URL="https://github.com/${REPO}/releases/download/${VERSION}/${BINARY}-${PLATFORM}"

echo "Installing ${BINARY} ${VERSION} for ${PLATFORM}..."

# Keep the download in the project's stable temp root; mktemp creates the
# file with exclusive permissions and avoids shared predictable filenames.
INSTALL_TMP_ROOT="${TMPDIR:-${HOME}/.local/tmp}/apimgr/cairnbin"
mkdir -p "${INSTALL_TMP_ROOT}/runs"
TMP_FILE="$(mktemp "${INSTALL_TMP_ROOT}/runs/cairnbin-XXXXXX")"
trap 'if [[ -e "${TMP_FILE}" ]]; then rm -- "${TMP_FILE}"; fi' EXIT

curl -q -LSsf "${URL}" -o "${TMP_FILE}"
chmod +x "${TMP_FILE}"

if [ -w "${INSTALL_DIR}" ]; then
    mv "${TMP_FILE}" "${INSTALL_DIR}/${BINARY}"
else
    sudo mv "${TMP_FILE}" "${INSTALL_DIR}/${BINARY}"
fi

echo "Installed ${BINARY} to ${INSTALL_DIR}/${BINARY}"
"${INSTALL_DIR}/${BINARY}" --version
