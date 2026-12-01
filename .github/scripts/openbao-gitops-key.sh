#!/usr/bin/env bash
# Reads the weigate-gitops deploy key from OpenBao for the gitops job of build.yml (ADR 0009):
# GitHub OIDC token (audience openbao) -> login at auth/github-actions, role weigate-gitops -> secret/data/ci/gitops.
# The JWT, the OpenBao token and every line of the key are masked before anything else is printed.
# deploy-key (multi-line) and source=openbao go to $GITHUB_OUTPUT only when every step succeeded.
# Secrets are passed to curl on stdin, never in its arguments.
#   env: OPENBAO_ADDR, ACTIONS_ID_TOKEN_REQUEST_URL, ACTIONS_ID_TOKEN_REQUEST_TOKEN (permissions id-token: write),
#        GITHUB_OUTPUT; optional OPENBAO_ROLE (weigate-gitops), OPENBAO_AUDIENCE (openbao)
# Needs curl and jq.
set -euo pipefail

fail() {
  echo "openbao-gitops-key: $*" >&2
  exit 1
}

role="${OPENBAO_ROLE:-weigate-gitops}"
audience="${OPENBAO_AUDIENCE:-openbao}"
[ -n "${OPENBAO_ADDR:-}" ] || fail "OPENBAO_ADDR is not set"
[ -n "${GITHUB_OUTPUT:-}" ] || fail "GITHUB_OUTPUT is not set"
if [ -z "${ACTIONS_ID_TOKEN_REQUEST_URL:-}" ] || [ -z "${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-}" ]; then
  fail "no OIDC token request URL or token: the job needs permissions id-token: write"
fi

fetch() { # fetch <curl args>...: request headers or body come on stdin
  curl -sS --fail --connect-timeout 5 --max-time 20 "$@"
}

resp="$(printf 'Authorization: bearer %s\n' "$ACTIONS_ID_TOKEN_REQUEST_TOKEN" |
  fetch -H @- "${ACTIONS_ID_TOKEN_REQUEST_URL}&audience=${audience}")" ||
  fail "GitHub OIDC token request failed"
jwt="$(jq -r '.value // empty' <<<"$resp" 2>/dev/null)" || jwt=""
[ -n "$jwt" ] || fail "GitHub OIDC response has no token"
echo "::add-mask::$jwt"

resp="$(jq -n --arg role "$role" --arg jwt "$jwt" '{role: $role, jwt: $jwt}' |
  fetch -X POST -H 'Content-Type: application/json' --data-binary @- "$OPENBAO_ADDR/v1/auth/github-actions/login")" ||
  fail "login to OpenBao at $OPENBAO_ADDR (auth/github-actions, role $role) failed"
token="$(jq -r '.auth.client_token // empty' <<<"$resp" 2>/dev/null)" || token=""
[ -n "$token" ] || fail "OpenBao login response has no client token"
echo "::add-mask::$token"

resp="$(printf 'X-Vault-Token: %s\n' "$token" | fetch -H @- "$OPENBAO_ADDR/v1/secret/data/ci/gitops")" ||
  fail "reading secret/ci/gitops from OpenBao failed"
key="$(jq -r '.data.data.deploy_key // empty' <<<"$resp" 2>/dev/null)" || key=""
while IFS= read -r line; do
  if [ -n "${line// /}" ]; then echo "::add-mask::$line"; fi
done <<<"$key"
case "$key" in
  -----BEGIN*PRIVATE\ KEY-----*-----END*PRIVATE\ KEY-----*) ;;
  *) fail "secret/ci/gitops has no deploy_key with a private key" ;;
esac

delimiter="EOF_$(od -An -tx1 -N16 /dev/urandom | tr -d ' \n')"
case "$key" in *"$delimiter"*) fail "output delimiter collides with the key" ;; esac
{
  echo "deploy-key<<$delimiter"
  printf '%s\n' "$key"
  echo "$delimiter"
  echo "source=openbao"
} >>"$GITHUB_OUTPUT"
echo "deploy key read from OpenBao (secret/ci/gitops)"
