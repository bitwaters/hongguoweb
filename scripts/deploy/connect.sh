#!/usr/bin/env bash
set -euo pipefail
umask 077
[[ "$GITHUB_REF" == refs/heads/main && "$GITHUB_SHA" =~ ^[a-f0-9]{40}$ ]]
[[ "$VPS_HOST" =~ ^[a-zA-Z0-9][a-zA-Z0-9.-]+$ && "$VPS_PORT" =~ ^[1-9][0-9]{0,4}$ ]]
[[ "$VPS_USER" =~ ^[a-z_][a-z0-9_-]*$ && "$VPS_USER" != root ]]
[[ -n "$VPS_KNOWN_HOSTS" && -n "$VPS_SSH_PRIVATE_KEY" ]]
case "$OPERATION" in
  rollback) [[ "$PREVIOUS" =~ ^sha256:[0-9a-f]{64}$ ]] ;;
  deploy|preflight) [[ -z "$PREVIOUS" ]] ;;
  *) exit 2 ;;
esac
scratch=$(mktemp -d)
trap 'rm -f -- "$scratch/key" "$scratch/hosts"; rmdir "$scratch"' EXIT
printf '%s\n' "$VPS_SSH_PRIVATE_KEY" >"$scratch/key"
printf '%s\n' "$VPS_KNOWN_HOSTS" >"$scratch/hosts"
unset VPS_SSH_PRIVATE_KEY VPS_KNOWN_HOSTS
printf '%s %s %s\n' "$OPERATION" "$GITHUB_SHA" "${PREVIOUS:--}" |
  ssh -T -F /dev/null -i "$scratch/key" -p "$VPS_PORT" \
    -o BatchMode=yes -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes \
    -o ConnectTimeout=15 -o ServerAliveInterval=20 -o ServerAliveCountMax=5 \
    -o UserKnownHostsFile="$scratch/hosts" -o GlobalKnownHostsFile=/dev/null \
    "$VPS_USER@$VPS_HOST" hgweb-release
