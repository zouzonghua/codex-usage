#!/usr/bin/env bash
set -euo pipefail

# Run only as PID 1 in an isolated PID namespace with its own /proc.
[[ $$ == 1 ]] || { echo "Expected an isolated PID namespace" >&2; exit 1; }
cli="${1:?Pass the path to codex-usage}"
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT
chmod 755 "$fixture"
export CODEX_HOME="$fixture/active" XDG_DATA_HOME="$fixture/store"
mkdir -p "$CODEX_HOME" "$fixture/other"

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
await_codex() {
    for attempt in {1..50}; do
        if [[ "$(cat "/proc/$1/comm")" == codex ]]; then return; fi
        sleep 0.02
    done
    return 1
}
await_codex "$own"
await_codex "$foreign"

"$cli" switch "$beta"
kill -0 "$own"
alpha="$("$cli" accounts | awk '$2 == "alpha@example.test" {print $1}')"
test -n "$alpha"
if "$cli" switch missing --close-codex; then exit 1; fi
kill -0 "$own"

"$cli" switch "$alpha" --close-codex
cmp "$CODEX_HOME/auth.json" "$fixture/alpha.json"
own_status=0
wait "$own" || own_status=$?
test "$own_status" = 143
kill -0 "$foreign" "$unrelated"

"$fixture/codex" 60 &
stopped=$!
await_codex "$stopped"
kill -STOP "$stopped"
if "$cli" switch "$beta" --close-codex >"$fixture/result" 2>&1; then exit 1; fi
grep -F "remaining PIDs: $stopped" "$fixture/result"
kill -0 "$stopped"
cmp "$CODEX_HOME/auth.json" "$fixture/alpha.json"
kill -CONT "$stopped"
stopped_status=0
wait "$stopped" || stopped_status=$?
test "$stopped_status" = 143
kill -TERM "$foreign" "$unrelated"
wait "$foreign" "$unrelated" || true
