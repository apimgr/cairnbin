#!/usr/bin/env bash
# shellcheck shell=bash
# - - - - - - - - - - - - - - - - - - - - - - - - -
##@Version           :  YYYYMMDDHHMM-git
# @@Author           :  Jason Hempstead
# @@Contact          :  git-admin@casjaysdev.pro
# @@License          :  WTFPL
# @@ReadME           :  README.md
# @@Copyright        :  Copyright: (c) 2026 Jason Hempstead, Casjays Developments
# @@Created          :  Wednesday, December 16, 2026 12:00 EST
# @@File             :  validate-official-site.sh
# @@Description      :  Read and validate the configured official site URL
# @@Changelog        :  Add shared CI official site validation
# @@TODO             :  None
# @@Other            :  Used by CI providers before writing build metadata
# @@Resource         :  None
# @@Terminal App     :  no
# @@sudo/root        :  no
# @@Template         :  shell/bash
# - - - - - - - - - - - - - - - - - - - - - - - - -
# shellcheck disable=SC1001,SC1003,SC2001,SC2003,SC2016,SC2031,SC2090,SC2115,SC2120,SC2155,SC2199,SC2229,SC2317,SC2329
# - - - - - - - - - - - - - - - - - - - - - - - - -
VERSION="YYYYMMDDHHMM-git"

set -eo pipefail

if [[ -f site.txt ]]; then
  if IFS= read -r line < site.txt; then
    site="$line"
  else
    site="${line:-}"
  fi
else
  site="${OFFICIAL_SITE:-}"
fi

if [[ "$site" == *$'\n'* || "$site" == *$'\r'* ]]; then
  printf '%s\n' 'OFFICIAL_SITE must be one line' >&2
  exit 1
fi

case "$site" in
  ''|http://*|https://*) ;;
  *) printf '%s\n' 'OFFICIAL_SITE must be an http(s) URL' >&2; exit 1 ;;
esac

if printf '%s' "$site" | grep -q '[^A-Za-z0-9._~:/?#@!&()*+,;=%-]'; then
  printf '%s\n' 'OFFICIAL_SITE contains characters outside a URL' >&2
  exit 1
fi

printf '%s\n' "$site"
