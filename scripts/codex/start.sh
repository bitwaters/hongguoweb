#!/usr/bin/env bash
source "$(dirname "$0")/env.sh"
umask 077
export DATA_DIR="$PWD/.cache/dev/data" CACHE_DIR="$PWD/.cache/dev/cache"
mkdir -p "$DATA_DIR" "$CACHE_DIR"
make build
echo "Development API at $PUBLIC_ORIGIN/health"
exec ./bin/hgweb serve
