#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
# Never address the running hgweb stack or load its .env.
unset COMPOSE_FILE COMPOSE_PROFILES OHG_API_PROXY OHG_MEDIA_PROXY OHG_SIGNER_URL
export PUBLIC_ORIGIN=https://localhost DEV_INSECURE_COOKIE=false
project="hgweb-ci-$(python3 -c 'import secrets; print(secrets.token_hex(8))')"

# Isolate image tags as well as the project, volumes and host ports.
override=$(mktemp)
cat >"$override" <<EOF
services:
  api:
    image: $project-api
    ports: !reset []
  verify:
    image: $project-verify
EOF
compose() { docker compose --env-file /dev/null -p "$project" -f docker-compose.yaml -f "$override" "$@"; }
cleanup() {
  compose down --volumes --remove-orphans --rmi all
  unlink "$override"
}
trap cleanup EXIT
compose config --quiet
compose build api verify
compose up -d --no-build --wait --wait-timeout 90 api
compose exec -T api python3 /tools/api-smoke.py
compose run --rm -T --no-deps verify
