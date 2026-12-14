#!/usr/bin/env bash
source "$(dirname "$0")/env.sh"
bash scripts/codex/doctor.sh
openspec validate --all --strict
if [[ -f web/package.json ]]; then
  for script in lint typecheck test build; do pnpm --dir web run "$script"; done
fi
make test build linux
python3 scripts/codex/smoke.py
python3 -m unittest discover -s scripts/deploy
git diff --exit-code -- go.mod go.sum scripts/codex/package-lock.json
