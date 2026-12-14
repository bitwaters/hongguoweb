#!/usr/bin/env bash
source "$(dirname "$0")/env.sh"
go version
[[ "$(go env GOVERSION)" == "$GOTOOLCHAIN" ]]
[[ "$(go env CGO_ENABLED)" == 1 ]] || { echo 'Race tests require cgo' >&2; exit 1; }
command -v cc make >/dev/null
node -v
node -e 'if (Number(process.versions.node.split(".")[0]) < 22) process.exit(1)'
python3 -c 'import sys; print(sys.version); assert sys.version_info >= (3,9)'
for tool in openspec pnpm; do
  bin="scripts/codex/node_modules/.bin/$tool"
  [[ -x "$bin" ]] || { echo "Run bash scripts/codex/setup.sh" >&2; exit 1; }
  "$bin" --version
done
if docker compose version 2>/dev/null && docker info >/dev/null 2>&1; then
  echo "Docker Compose is available"
else
  echo "Compose tests run separately on GitHub"
fi
