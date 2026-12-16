#!/usr/bin/env bash
set -euo pipefail

cli="${1:?Pass the path to codex-usage}"
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
export CODEX_HOME="$fixture/current"
export XDG_DATA_HOME="$fixture/data"
export XDG_CONFIG_HOME="$fixture/config"
export CFFIXED_USER_HOME="$fixture"
mkdir -p "$CODEX_HOME" "$fixture/other"

"$cli" --help
install -m 755 "$cli" "$fixture/cu"
[[ "$("$fixture/cu" status --help)" == 'Usage: cu status [--json]'* ]]
[[ "$("$fixture/cu" update --help)" == 'Usage: cu update [--beta] [--check]'* ]]
[[ "$("$fixture/cu" help switch)" == 'Usage: cu switch <id>'* ]]
if "$cli" status --json; then
    echo 'Expected status to fail with no login' >&2
    exit 1
fi

make_login() {
    local name="$1" directory="$2" claims
    claims="$(printf '{"email":"%s@example.test"}' "$name" | base64 | tr -d '=\n')"
    printf '{"tokens":{"access_token":"fake.%s.fake","account_id":"%s"}}\n' "$claims" "$name" > "$directory/auth.json"
}

make_login alpha "$CODEX_HOME"
make_login beta "$fixture/other"
cp "$CODEX_HOME/auth.json" "$fixture/alpha.json"

"$cli" import "$fixture/other"
beta_id="$("$cli" accounts | awk '$2 == "beta@example.test" {print $1}')"
"$cli" switch "$beta_id"
cmp "$CODEX_HOME/auth.json" "$fixture/other/auth.json"

alpha_id="$("$cli" accounts | awk '$2 == "alpha@example.test" {print $1}')"
"$cli" switch "$alpha_id"
cmp "$CODEX_HOME/auth.json" "$fixture/alpha.json"
"$cli" accounts | awk '$1 == "*" && $2 == "system" && $3 == "alpha@example.test" { found = 1 } END { exit !found }'

file_mode() {
    if [[ "$(uname -s)" == Linux ]]; then
        stat -c '%a' "$1"
    else
        stat -f '%Lp' "$1"
    fi
}

test "$(file_mode "$CODEX_HOME/auth.json")" = 600
for id in "$alpha_id" "$beta_id"; do
    test "$(file_mode "$XDG_DATA_HOME/CodexUsage/accounts/$id/auth.json")" = 600
done

# A dangling link is readable by neither root nor an ordinary user.
mv "$CODEX_HOME/auth.json" "$fixture/last-active.json"
ln -s "$fixture/missing.json" "$CODEX_HOME/auth.json"
if "$cli" switch "$beta_id"; then
    echo 'Expected switch to reject an unreadable active credential' >&2
    exit 1
fi
test -L "$CODEX_HOME/auth.json"
rm "$CODEX_HOME/auth.json"
"$cli" switch "$beta_id"
cmp "$CODEX_HOME/auth.json" "$fixture/other/auth.json"
"$cli" import

mkdir -p "$fixture/bin" "$fixture/login"
make_login gamma "$fixture/login"
export LOGIN_FIXTURE="$fixture/login/auth.json"
export LOGIN_HOME_LOG="$fixture/device-home"
export PATH="$fixture/bin:$PATH"
cat > "$fixture/bin/codex" <<'DEVICE'
#!/bin/sh
set -eu
if [ "${LOGIN_BROWSER:-0}" = 1 ]; then
    test "$*" = '-c cli_auth_credentials_store="file" login'
else
    test "$*" = '-c cli_auth_credentials_store="file" login --device-auth'
fi
test -z "${OPENAI_API_KEY:-}"
case "$CODEX_HOME" in
    "$XDG_DATA_HOME/CodexUsage/.device-login-"*) ;;
    *) exit 1 ;;
esac
if [ "$(uname -s)" = Linux ]; then
    mode="$(stat -c '%a' "$CODEX_HOME")"
else
    mode="$(stat -f '%Lp' "$CODEX_HOME")"
fi
test "$mode" = 700
printf '%s\n' "$CODEX_HOME" > "$LOGIN_HOME_LOG"
cp "$LOGIN_FIXTURE" "$CODEX_HOME/auth.json"
if [ "${LOGIN_CANCEL:-0}" = 1 ]; then
    kill -TERM "$PPID"
    exec sleep 30
fi
test "${LOGIN_FAIL:-0}" = 0
DEVICE
chmod +x "$fixture/bin/codex"
if LOGIN_FAIL=1 "$cli" -p codex login; then
    echo "Expected failed device login to reject staged credentials" >&2
    exit 1
fi
test -s "$LOGIN_HOME_LOG"
test ! -e "$(cat "$LOGIN_HOME_LOG")"
if "$cli" accounts | grep -q "gamma@example.test"; then
    echo "Failed login unexpectedly saved an account" >&2
    exit 1
fi
cmp "$CODEX_HOME/auth.json" "$fixture/other/auth.json"
rm "$LOGIN_HOME_LOG"
if LOGIN_BROWSER=1 LOGIN_CANCEL=1 "$cli" -p codex login --browser; then
    echo "Expected cancelled device login to reject staged credentials" >&2
    exit 1
fi
test -s "$LOGIN_HOME_LOG"
test ! -e "$(cat "$LOGIN_HOME_LOG")"
cmp "$CODEX_HOME/auth.json" "$fixture/other/auth.json"
if "$cli" accounts | grep -q "gamma@example.test"; then
    echo "Cancelled login unexpectedly saved an account" >&2
    exit 1
fi
LOGIN_BROWSER=1 OPENAI_API_KEY=fixture "$cli" -p codex login --browser 2>"$fixture/browser-hint"
grep -F "ssh -N -o ExitOnForwardFailure=yes -L localhost:1455:localhost:1455 -- '$(id -un)@$(hostname)'" "$fixture/browser-hint"
test ! -e "$(cat "$LOGIN_HOME_LOG")"
cmp "$CODEX_HOME/auth.json" "$fixture/other/auth.json"
gamma_id="$("$cli" accounts | awk '$2 == "gamma@example.test" {print $1}')"
printf '1\n' | "$cli" login
test "$("$cli" accounts | awk '$2 == "gamma@example.test" {print $1}')" = "$gamma_id"
gamma_auth="$XDG_DATA_HOME/CodexUsage/accounts/$gamma_id/auth.json"
if LOGIN_FIXTURE="$fixture/alpha.json" "$cli" -p codex login "$gamma_id"; then
    echo 'Expected reauthorization to reject a different account' >&2
    exit 1
fi
test ! -e "$(cat "$LOGIN_HOME_LOG")"
cmp "$gamma_auth" "$LOGIN_FIXTURE"
sed 's/\.fake"/.renewed"/' "$LOGIN_FIXTURE" > "$fixture/reauthorized.json"
LOGIN_BROWSER=1 LOGIN_FIXTURE="$fixture/reauthorized.json" "$cli" -p codex login "$gamma_id" --browser
cmp "$gamma_auth" "$fixture/reauthorized.json"
cmp "$CODEX_HOME/auth.json" "$fixture/other/auth.json"
if "$cli" remove "$beta_id"; then
    echo 'Expected remove to reject the active account' >&2
    exit 1
fi
"$cli" remove "$gamma_id"
test ! -e "$gamma_auth"
cmp "$CODEX_HOME/auth.json" "$fixture/other/auth.json"
