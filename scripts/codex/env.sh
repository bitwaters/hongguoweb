#!/usr/bin/env bash
# Shared by development scripts, never sourced during deployment.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
export PATH="$PWD/scripts/codex/node_modules/.bin:$PATH"
export GOTOOLCHAIN="go$(cat .go-version)"
export OPENSPEC_TELEMETRY=0
export LISTEN_ADDR=127.0.0.1:8080 PUBLIC_ORIGIN=http://127.0.0.1:8080 DEV_INSECURE_COOKIE=true
export NO_PROXY=127.0.0.1,localhost no_proxy=127.0.0.1,localhost
unset OHG_API_PROXY OHG_MEDIA_PROXY OHG_SIGNER_URL MEDIA_PROFILE_DIR HGWEB_MEDIA_TEST
unset DATA_DIR CACHE_DIR DATABASE_URL
