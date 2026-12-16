#!/usr/bin/env bash
set -euo pipefail

# Run only as PID 1 in an isolated PID namespace with its own /proc.
[[ $$ == 1 ]] || { echo "Expected an isolated PID namespace" >&2; exit 1; }
cli="${1:?Pass the path to codex-usage}"
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
chmod 755 "$fixture"
export CODEX_HOME="$fixture/active" ANTIGRAVITY_HOME="$fixture/agy-active" XDG_DATA_HOME="$fixture/store"
mkdir -p "$CODEX_HOME" "$ANTIGRAVITY_HOME" "$fixture/other" "$fixture/agy-other"

make_login() {
    local name="$1" home="$2" claims
    claims="$(printf '{"email":"%s@example.test"}' "$name" | base64 -w0 | tr -d '=')"
    printf '{"tokens":{"access_token":"fake.%s.fake","account_id":"%s"}}\n' "$claims" "$name" > "$home/auth.json"
}
make_login alpha "$CODEX_HOME"
make_login beta "$fixture/other"
cp "$CODEX_HOME/auth.json" "$fixture/alpha.json"
"$cli" import "$fixture/other"
beta="$("$cli" accounts | awk '$2 == "beta@example.test" {print $1}')"
test -n "$beta"

install -m 755 "$(command -v sleep)" "$fixture/codex"
"$fixture/codex" 60 &
own=$!
setpriv --reuid 65534 --regid 65534 --clear-groups "$fixture/codex" 60 &
foreign=$!
sleep 60 &
unrelated=$!
await_comm() {
    local pid="$1" expected="$2"
    for attempt in {1..50}; do
        if [[ "$(cat "/proc/$pid/comm")" == "$expected" ]]; then return; fi
        sleep 0.02
    done
    return 1
}
await_comm "$own" codex
await_comm "$foreign" codex

# Missing account ID must fail without killing running codex processes.
if "$cli" switch missing; then exit 1; fi
kill -0 "$own"

# Default switch sends SIGTERM (143) to own codex processes without touching foreign/unrelated ones.
"$cli" switch "$beta"
own_status=0
wait "$own" || own_status=$?
test "$own_status" = 143
kill -0 "$foreign" "$unrelated"

alpha="$("$cli" accounts | awk '$2 == "alpha@example.test" {print $1}')"
test -n "$alpha"

# Stopped process ignores SIGTERM and must be terminated by SIGKILL (137) fallback.
"$fixture/codex" 60 &
stopped=$!
await_comm "$stopped" codex
kill -STOP "$stopped"
"$cli" switch "$alpha"
cmp "$CODEX_HOME/auth.json" "$fixture/alpha.json"
stopped_status=0
wait "$stopped" || stopped_status=$?
test "$stopped_status" = 137

# Antigravity switch closes own agy processes by default.
printf '{"id_token_email":"agy1@example.test","token":"t1"}\n' > "$ANTIGRAVITY_HOME/antigravity-oauth-token-unified"
printf '{"id_token_email":"agy2@example.test","token":"t2"}\n' > "$fixture/agy-other/antigravity-oauth-token-unified"
"$cli" import -p antigravity "$fixture/agy-other"
agy2="$("$cli" accounts -p antigravity | awk '$2 == "agy2@example.test" {print $1}')"
test -n "$agy2"

install -m 755 "$(command -v sleep)" "$fixture/agy"
"$fixture/agy" 60 &
own_agy=$!
await_comm "$own_agy" agy
if "$cli" switch -p antigravity missing; then exit 1; fi
kill -0 "$own_agy"
"$cli" switch -p antigravity "$agy2"
agy_status=0
wait "$own_agy" || agy_status=$?
test "$agy_status" = 143
kill -0 "$foreign" "$unrelated"

kill -TERM "$foreign" "$unrelated"
wait "$foreign" "$unrelated" || true
