#!/usr/bin/env bash
# Checks openbao-gitops-key.sh against a fake curl that plays the GitHub OIDC endpoint and OpenBao.
# Needs jq; no network.
set -euo pipefail

script="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/openbao-gitops-key.sh"
bash -n "$script"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin"
fail=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fail=1; }
expect() {
  if [ "$3" = "$2" ]; then ok "$1"; else bad "$1: want '$2', got '$3'"; fi
}
has() { # has <name> <file> <fixed string>
  if grep -qF -- "$3" "$2"; then ok "$1"; else bad "$1: no '$3' in $(basename "$2")"; fi
}
lacks() {
  if grep -qF -- "$3" "$2"; then bad "$1: '$3' in $(basename "$2")"; else ok "$1"; fi
}

# The marker is split so that private key detectors do not flag this file.
marker="PRIVATE"" KEY-----"
key="$(printf -- '-----BEGIN OPENSSH %s\nAAAAfakeline1\nAAAAfakeline2\n-----END OPENSSH %s' "$marker" "$marker")"

# Fake curl: logs its arguments and stdin, answers by URL; FAKE_FAIL=<oidc|login|read> fails that call,
# FAKE_EMPTY=<oidc|login|read> answers it without the expected field.
cat >"$tmp/bin/curl" <<'FAKE'
#!/usr/bin/env bash
url="${*: -1}"
stdin="$(cat)"
{ echo "ARGS $*"; echo "STDIN $stdin"; } >>"$FAKE_LOG"
case "$url" in
  https://oidc.example/token*) call=oidc ;;
  */v1/auth/github-actions/login) call=login ;;
  */v1/secret/data/ci/gitops) call=read ;;
  *) echo "unexpected url $url" >&2; exit 3 ;;
esac
if [ "${FAKE_FAIL:-}" = "$call" ]; then echo "curl: (22) The requested URL returned error: 403" >&2; exit 22; fi
empty=false
[ "${FAKE_EMPTY:-}" = "$call" ] && empty=true
case "$call" in
  oidc)
    [ "$stdin" = "Authorization: bearer request-token-123" ] || exit 22
    $empty && { echo '{}'; exit 0; }
    echo '{"value":"jwt-abc.def.ghi"}' ;;
  login)
    [ "$(jq -r '.role + " " + .jwt' <<<"$stdin")" = "weigate-gitops jwt-abc.def.ghi" ] || exit 22
    $empty && { echo '{"auth":null}'; exit 0; }
    echo '{"auth":{"client_token":"s.bao-token-456"}}' ;;
  read)
    [ "$stdin" = "X-Vault-Token: s.bao-token-456" ] || exit 22
    $empty && { echo '{"data":{"data":{"github_token":"x"}}}'; exit 0; }
    jq -n --arg k "$FAKE_KEY" '{data: {data: {deploy_key: $k}}}' ;;
esac
FAKE
chmod +x "$tmp/bin/curl"

run() { # run <case>: env FAKE_FAIL / FAKE_EMPTY / unset vars come from the caller
  : >"$tmp/out"
  : >"$tmp/log"
  PATH="$tmp/bin:$PATH" FAKE_LOG="$tmp/log" FAKE_KEY="$key" GITHUB_OUTPUT="$tmp/out" \
    OPENBAO_ADDR="${OPENBAO_ADDR-http://openbao.test:8200}" \
    ACTIONS_ID_TOKEN_REQUEST_URL="${REQ_URL-https://oidc.example/token?api-version=2.0}" \
    ACTIONS_ID_TOKEN_REQUEST_TOKEN="${REQ_TOKEN-request-token-123}" \
    "$script" >"$tmp/stdout" 2>"$tmp/stderr"
}

# Success.
if run; then ok "success exits 0"; else bad "success exits $?: $(cat "$tmp/stderr")"; fi
has "audience openbao requested" "$tmp/log" "ARGS -sS --fail --connect-timeout 5 --max-time 20 -H @- https://oidc.example/token?api-version=2.0&audience=openbao"
has "login at auth/github-actions" "$tmp/log" "http://openbao.test:8200/v1/auth/github-actions/login"
has "reads secret/data/ci/gitops" "$tmp/log" "http://openbao.test:8200/v1/secret/data/ci/gitops"
for secret in request-token-123 jwt-abc.def.ghi s.bao-token-456 AAAAfakeline1; do
  if grep '^ARGS' "$tmp/log" | grep -qF -- "$secret"; then bad "$secret in curl arguments"; else ok "$secret not in curl arguments"; fi
done
for secret in jwt-abc.def.ghi s.bao-token-456 "-----BEGIN OPENSSH $marker" AAAAfakeline1 AAAAfakeline2 "-----END OPENSSH $marker"; do
  has "masked: $secret" "$tmp/stdout" "::add-mask::$secret"
done
lacks "request token not printed" "$tmp/stdout" "request-token-123"
delim="$(sed -n 's/^deploy-key<<//p' "$tmp/out")"
case "$delim" in EOF_????????????????????????????????) ok "random delimiter" ;; *) bad "delimiter '$delim'" ;; esac
expect "deploy-key output" "$key" "$(sed -n "/^deploy-key<<$delim\$/,/^$delim\$/p" "$tmp/out" | sed '1d;$d')"
expect "source output" "source=openbao" "$(tail -n1 "$tmp/out")"
expect "output lines" 7 "$(wc -l <"$tmp/out" | tr -d ' ')"
run || true
delim2="$(sed -n 's/^deploy-key<<//p' "$tmp/out")"
if [ "$delim" != "$delim2" ]; then ok "delimiter differs between runs"; else bad "same delimiter twice"; fi

# Failures: non-zero exit, a clear message and nothing in GITHUB_OUTPUT.
failure() { # failure <name> <message part>
  if run; then bad "$1: exits 0"; else ok "$1: fails"; fi
  has "$1: message" "$tmp/stderr" "$2"
  expect "$1: no output" "" "$(cat "$tmp/out")"
}
REQ_TOKEN="" failure "no id-token permission" "permissions id-token: write"
OPENBAO_ADDR="" failure "no OPENBAO_ADDR" "OPENBAO_ADDR is not set"
FAKE_FAIL=oidc failure "OIDC request fails" "GitHub OIDC token request failed"
FAKE_EMPTY=oidc failure "OIDC without token" "GitHub OIDC response has no token"
FAKE_FAIL=login failure "login rejected" "login to OpenBao at http://openbao.test:8200"
FAKE_EMPTY=login failure "login without token" "OpenBao login response has no client token"
FAKE_FAIL="read" failure "read denied" "reading secret/ci/gitops from OpenBao failed"
FAKE_EMPTY="read" failure "no deploy_key" "secret/ci/gitops has no deploy_key with a private key"
lacks "failure message: token not leaked" "$tmp/stderr" "s.bao-token-456"

exit "$fail"
