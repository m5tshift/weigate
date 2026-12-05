#!/usr/bin/env bash
# Fails if charts, Dockerfiles or infra use Bitnami images or charts (AGENTS.md),
# or if tracked files leak private LAN IPs (192.168.x.x) or local user paths.
set -euo pipefail
cd "$(dirname "$0")/../.."

fail=0

out=$({
  grep -rniI bitnami charts infra --include='*.yaml' --include='*.yml' --include='*.tpl' --include='*.tf' || true
  find . -name 'Dockerfile*' -not -path './.git/*' -print0 | xargs -0 grep -niI bitnami || true
})
if [ -n "$out" ]; then
  echo "policy: Bitnami images and charts are forbidden"
  echo "$out"
  fail=1
fi

ip_out=$(git ls-files -z | grep -zv '^\.github/scripts/policy\.sh$' | xargs -0 grep -nIE '(^|[^0-9])192\.168\.[0-9]{1,3}\.[0-9]{1,3}([^0-9]|$)' 2>/dev/null || true)
if [ -n "$ip_out" ]; then
  echo "policy: private 192.168.x.x addresses are forbidden (use RFC 5737 192.0.2.0/24 for examples)"
  echo "$ip_out"
  fail=1
fi

path_out=$(git ls-files -z | grep -zv '^\.github/scripts/policy\.sh$' | xargs -0 grep -nIE '/Users/[A-Za-z0-9][A-Za-z0-9._-]*|C:\\Users\\[A-Za-z0-9][A-Za-z0-9._-]*' 2>/dev/null || true)
if [ -n "$path_out" ]; then
  echo "policy: local user home paths (/Users/... or C:\\Users\\...) are forbidden"
  echo "$path_out"
  fail=1
fi

if [ "$fail" -ne 0 ]; then
  exit 1
fi
echo "policy: ok"
