#!/usr/bin/env bash
source "$(dirname "$0")/env.sh"
for cmd in go make cc node npm python3; do
  command -v "$cmd" >/dev/null || { echo "Missing $cmd" >&2; exit 1; }
done
go mod download
go mod verify
npm ci --prefix scripts/codex --ignore-scripts --no-audit --no-fund
if [[ -f web/package.json ]]; then
  pnpm --dir web install --frozen-lockfile
fi
bash scripts/codex/doctor.sh
make build
