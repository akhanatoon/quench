#!/usr/bin/env bash
# End-to-end smoke test of quench's Docker sandbox mode.
#
# Copies the fixtures in testdata/smoke/{go,node} into throwaway git repos and, for each, runs
# `quench run --json` in Docker mode three times: a passing change must exit 0 with the test check
# `passed` inside Docker, and a breaking change must exit non-zero with the check `failed` and a
# parsed failure. Used by CI (docker-smoke job), by release.yml before goreleaser, and locally.
#
# Usage: scripts/docker-smoke.sh [path/to/quench]   (builds ./cmd/quench when omitted)
# Needs: docker, git, jq, go (only when building).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK="$(mktemp -d)"
QUENCH="${1:-${QUENCH_BIN:-}}"
REPOS=()
FAILED=0

cleanup() {
  local rc=$?
  for repo in "${REPOS[@]:-}"; do
    [ -n "$repo" ] || continue
    # Remove only the warm container, caches and volumes quench created for this temp repo.
    (cd "$repo" && "$QUENCH" warm down --purge-cache >/dev/null 2>&1) || true
  done
  rm -rf "$WORK"
  exit $rc
}
trap cleanup EXIT

log() { printf '[smoke] %s\n' "$*"; }
fail() { printf '[smoke] FAIL: %s\n' "$*" >&2; FAILED=1; }

command -v docker >/dev/null || { echo "docker not found" >&2; exit 2; }
command -v jq >/dev/null || { echo "jq not found" >&2; exit 2; }
docker info >/dev/null 2>&1 || { echo "docker daemon unavailable" >&2; exit 2; }

if [ -z "$QUENCH" ]; then
  QUENCH="$WORK/quench"
  log "building quench"
  (cd "$ROOT" && go build -o "$QUENCH" ./cmd/quench)
fi
QUENCH="$(cd "$(dirname "$QUENCH")" && pwd)/$(basename "$QUENCH")"

# assert_run <label> <expected: pass|fail> <repo>
# Runs `quench run --json` and checks the report of the check named "test".
assert_run() {
  local label="$1" want="$2" repo="$3"
  local out="$WORK/$label.json" rc=0
  (cd "$repo" && "$QUENCH" run --json --no-cache >"$out" 2>"$WORK/$label.err") || rc=$?
  if [ "$want" = pass ]; then
    [ "$rc" -eq 0 ] || { fail "$label: exit $rc, want 0"; cat "$WORK/$label.err" "$out" >&2; return; }
  else
    [ "$rc" -eq 1 ] || { fail "$label: exit $rc, want 1"; cat "$WORK/$label.err" "$out" >&2; return; }
  fi
  jq -e '.mode | startswith("docker")' "$out" >/dev/null || { fail "$label: not a Docker run (mode $(jq -r .mode "$out"))"; return; }

  local status env
  status="$(jq -r '.checks[] | select(.name=="test") | .status' "$out")"
  env="$(jq -r '.checks[] | select(.name=="test") | (.environmental // false)' "$out")"
  if [ "$want" = pass ]; then
    [ "$status" = passed ] || { fail "$label: test status '$status', want passed"; cat "$out" >&2; return; }
    [ "$env" = false ] || { fail "$label: test check flagged environmental"; cat "$out" >&2; return; }
    jq -e '.checks[] | select(.name=="test") | (.tests_run // 1) >= 1' "$out" >/dev/null \
      || { fail "$label: test check ran zero tests"; cat "$out" >&2; return; }
  else
    [ "$status" = failed ] || { fail "$label: test status '$status', want failed"; cat "$out" >&2; return; }
    [ "$env" = false ] || { fail "$label: failure classified as environmental"; cat "$out" >&2; return; }
    jq -e '.checks[] | select(.name=="test") | (.failures | length) >= 1 and (.failures[0].message | length) > 0' "$out" >/dev/null \
      || { fail "$label: no parsed failure in report"; cat "$out" >&2; return; }
  fi
  log "$label: ok (exit $rc, test $status, $(jq -r '.mode' "$out"), $(jq -r '.duration_ms' "$out") ms)"
}

smoke_stack() {
  local stack="$1" good_cmd="$2" bad_cmd="$3"
  local repo="$WORK/repo-$stack"
  REPOS+=("$repo")
  mkdir -p "$repo"
  cp -R "$ROOT/testdata/smoke/$stack/." "$repo/"
  (
    cd "$repo"
    git init -q
    git add -A
    git -c user.name=smoke -c user.email=smoke@example.invalid -c commit.gpgsign=false commit -qm base
  )

  log "$stack: docker mode, passing change"
  (cd "$repo" && eval "$good_cmd")
  assert_run "$stack-pass" pass "$repo"

  log "$stack: docker mode, breaking change"
  (cd "$repo" && git checkout -q -- . && eval "$bad_cmd")
  assert_run "$stack-fail" fail "$repo"

  (cd "$repo" && git checkout -q -- .)
}

smoke_stack go \
  "echo '// touched' >> add.go" \
  "sed -i 's/a + b/a - b/' add.go"

smoke_stack node \
  "echo '// touched' >> src/add.js" \
  "sed -i 's/a + b/a - b/' src/add.js"

if [ "$FAILED" -ne 0 ]; then
  echo "[smoke] docker smoke FAILED" >&2
  exit 1
fi
log "docker smoke passed"
