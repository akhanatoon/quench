<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/logo-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="assets/logo-light.svg" />
  <img alt="quench" src="assets/logo-dark.svg" width="260" />
</picture>

<p><strong>Warm-sandbox, diff-aware verification for AI coding agents — in ~1 second, not CI minutes.</strong></p>

<p>
  <a href="https://github.com/akhanatoon/quench/actions/workflows/ci.yml"><img src="https://github.com/akhanatoon/quench/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/akhanatoon/quench/releases"><img src="https://img.shields.io/github/v/release/akhanatoon/quench?color=22b8cf" alt="Release" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-blue.svg" alt="License: MIT" /></a>
</p>

</div>

`quench` is a single-binary Go CLI and native `stdio` MCP server that verifies only what changed in `git diff` (plus direct reverse-importers) inside a persistent warm Docker container or locally, returning a compressed, token-lean JSON report coding agents can fix in a single turn.

<p align="center">
  <img src="assets/demo.gif" alt="quench warm-sandbox diff verification demo" width="880" />
</p>

---

## Why `quench`?

Coding agents waste **minutes** and **thousands of context tokens** running full test suites or cold container builds on every edit:

| Workflow | Cold Setup | Scope | Measured Latency | Agent Output Cost |
| :--- | :--- | :--- | :--- | :--- |
| **Classic CI Push Loop** | Full image + dep install | Entire repository | `2m – 8m` | Manual log scraping |
| **Raw `go test -v ./...`** *(4-service monorepo)* | Host state drift | All 4 Go services | `41.4s` | `43.5 KB` (~10.9k tokens) |
| **`quench` (Diff-Aware + Compact JSON)** | **none** (`--local`) / **~1.7s** warm Docker | **Changed pkg + reverse importers** | **`4.13s`** *(uncached)* / **`2.18s`** *(cached)* | **`702 B`** (`98.4%` smaller, 9 checks skipped) |

> Measured on a real polyglot monorepo (4 Go services + Next.js) after a single-file edit: `quench run --local --compact --no-cache --json` ran in `4.13s` (`~10x` faster than full `go test -v ./...` at `41.4s`) and compressed `16.6 KB` of scoped raw stdout (`43.5 KB` full suite) down to `702 B` of indented JSON (`95.8%–98.4%` reduction).
>
> **Warm Docker latency.** The `4.13s` figure is `--local`, which has no container overhead. In warm Docker mode the first run creates the per-repo container and installs dependencies (measured `15s` for a Go repo and `70s` for a pnpm monorepo with the image already pulled; pulling the image adds about `35s`). After that, a one-line edit verifies in about `1.7–1.9s` end to end, `0.4–0.9s` more than `--local` on the same edit; a `go.mod` change re-runs the dependency sync (`~4s`). Measured on spf13/cobra and changesets with Docker 29.10 in WSL2.
>
> **False-negative field check.** Diff scoping is only useful if it does not skip a test that would fail. We inserted a failing statement into real functions of open-source repos and compared the scoped run against the full suite: spf13/cobra, pallets/click and changesets (36 cases + 226 extra mutants), then kubernetes-sigs/kustomize (`go.work`, 66 cases + 27 re-checks with the default per-module config, 26 of them functions covered only by other modules' tests) and TanStack/query (35 cases). No scoped run missed a failing package. Two go.work bugs found this way (one a real false negative with per-module checks) are fixed in v0.6.4. Mutations were crude (`panic`/`throw` at function entry), so this bounds scoping bugs, not test quality.

### Key Capabilities

1. **Diff-Aware + Transitive Dependency Graph** — Inspects staged, unstaged, untracked, **deleted**, and `--base <ref>` changes; resolves affected Go packages **plus full transitive reverse-importers** via stdlib `go/parser` (including `go.work` multi-module repos), Node/TS imports across `package.json` `workspaces` and `pnpm-workspace.yaml` (with `tsconfig` `extends` chains and Vitest/Jest related tests), Python transitive import graphs (including `src` layouts, string references, and directory-scoped nested `conftest.py`), and Rust Cargo workspaces (`scope: changed_crates`, `{{crates}}` expanding `-p` for changed crates and transitive dependents). Escalates to a full-suite run when critical manifests (`go.mod`, `package.json`, `tsconfig*.json`, `pyproject.toml`, `tox.ini`, `setup.cfg`, `Cargo.toml`, `rust-toolchain*`, `.cargo/config*`, root lint/test configs) or deleted packages require it.
2. **Polyglot & Monorepo Zero-Config + Argv-Based Parsers** — Detects root and nested workspaces (`apps/*`, `services/*`, `packages/*`, `backend/`, `frontend/`, `web/`, `api/`, `src-tauri/`) across **Go, Node/TypeScript, Python, and Rust** with per-check `working_dir` isolation and explicit check `kind` (`test`, `lint`, `typecheck`, `build`). Selects parsers by tokenizing `argv` (handling wrappers like `npx`, `pnpm --filter … exec`, `uv run`, `sh -c`, `docker run` without matching path substrings), including `pyright`, `biome`, `oxlint`, `nextest`, `node-test` (`node:test`), `bun-test` (`bun test`), and `junit-xml` (JUnit XML) with CRLF normalization.
3. **Warm Docker Sandbox + Lockfile Hash Sync** — Keeps a per-repo background container (`quench-warm-<hash8>`) alive with named dependency cache volumes (`/go/pkg/mod`, `node_modules`, `pip`, `cargo/registry`). Hashes lockfiles so dependency installs run **only** when lockfiles actually change, and supports post-sync `network: none` isolation.
4. **Token-Lean Output + Retries, Audit & Stats** — Swallows passing test noise, strips ANSI codes, deduplicates diagnostics, caps output at 10 unique failures (`file`, `line`, `symbol`, `message`, `suggested_scope`, `raw_excerpt`), and reports exact `output_stats` (`raw_bytes`, `report_bytes`, `reduction_pct`). Supports `retries` / `default_retries` (0–3) for `test`-kind checks with `[PASS~]` flaky-pass reporting, `--audit` false-negative measurement (`narrow_reason`) against a forced full-suite run, `[ENV]` environmental/missing-tool failure classification (`env_failures`), and `quench stats` telemetry.
5. **Concurrent MCP Server + One-Command Onboarding** — Native `stdio` MCP server (`quench mcp`) handling up to 4 concurrent tool calls with `notifications/cancelled` process-tree cancellation (local and warm Docker) and per-check `notifications/progress`, `explain_scope`, `get_last_report`, `quench mcp install --client claude|codex|cursor|opencode`, and `quench doctor`.

---

## Installation

### Homebrew (macOS / Linux)

```bash
brew install akhanatoon/tap/quench
```

### One-Line Installer (Linux / macOS)

```bash
curl -fsSL https://raw.githubusercontent.com/akhanatoon/quench/main/scripts/install.sh | sh
```

### One-Line Installer (Windows PowerShell)

```powershell
irm https://raw.githubusercontent.com/akhanatoon/quench/main/scripts/install.ps1 | iex
```

### Go Install

```bash
go install github.com/akhanatoon/quench/cmd/quench@latest
```

### Prebuilt Binaries

Download single static binaries for **Linux**, **macOS** (`amd64` / `arm64`), and **Windows** from [GitHub Releases](https://github.com/akhanatoon/quench/releases).

---

## Quick Start (CLI)

```bash
# Check git, Docker, detected stack(s), and local toolchains
quench doctor

# Zero-config diff-aware verification (warm Docker sandbox by default)
quench run

# Run directly on host, auto-fix formatting/lint first, or suppress pre-existing legacy lint lines
quench run --local --fix
quench run --local --changed-lines-only --compact

# Re-run failing test-kind checks up to 2 times and report fail-then-pass as flaky ([PASS~])
quench run --retries 2

# Emit token-lean JSON, SARIF 2.1.0, or GitHub Actions annotations
quench run --base main --format json
# Read config from another git ref (e.g. older branches/worktrees) or override timeout
quench run --base origin/main --config origin/main:quench.yaml --timeout 180s --json
quench run --format sarif
quench run --format github

# Measure scoping accuracy: also run the full suite and report checks the diff-scoped run missed
quench run --local --audit
quench stats

# Continuous debounced watch mode inside warm sandbox
quench watch --local

# Install a non-destructive pre-push git hook
quench hook install pre-push --fail-fast

# Benchmark local vs memo-cached vs warm Docker on your repo
quench bench --runs 3

# Generate an explicit quench.yaml tailored to your repo
quench init

# Manage warm sandboxes manually
quench warm up
quench warm status
quench warm down --purge-cache
quench warm gc
```

**Exit Codes:** `0` = all checks passed (or no matching changed files), `1` = check failure, `2` = configuration/runtime error.

---

## MCP Setup for Coding Agents

`quench mcp` exposes five tools over `stdio` JSON-RPC 2.0 (all supporting optional `project_dir`, confined to the startup workspace root unless `--allow-dir` / `QUENCH_MCP_ALLOW_DIRS` is set):
- `verify_changes` (`project_dir`, `base_ref`, `checks`, `mode`, `fail_fast`, `changed_lines_only`, `no_cache`, `fix`, `compact`, `config`, `timeout`, `audit`)
- `sandbox_status` (`project_dir`)
- `sandbox_reset` (`project_dir`, `purge_cache`)
- `explain_scope` (`project_dir`, `base_ref`, `checks`, `config`) — resolver dry run: which checks would run and why
- `get_last_report` (`project_dir`)

Requests run concurrently (up to 4 tool calls at once); `notifications/cancelled` stops a run and kills its process tree, and a `progressToken` yields per-check `notifications/progress`.

### One-Command Registration

```bash
# Preview changes first with --dry-run
quench mcp install --client claude --dry-run

# Register directly
quench mcp install --client claude      # writes .mcp.json (add --global for ~/.claude.json)
quench mcp install --client codex       # updates ~/.codex/config.toml
quench mcp install --client cursor      # writes .cursor/mcp.json
quench mcp install --client opencode    # writes opencode.json
```

Or via Claude Code CLI:

```bash
claude mcp add quench -- quench mcp
```

---

## JSON Output Contract

```json
{
  "status": "failed",
  "mode": "docker-warm",
  "project_dir": "/workspace/my-service",
  "duration_ms": 640,
  "changed_files": ["internal/diff/git.go"],
  "summary": {
    "total_checks": 2,
    "passed": 1,
    "failed": 1,
    "skipped": 0
  },
  "output_stats": {
    "raw_bytes": 14820,
    "report_bytes": 512,
    "reduction_pct": 96.5
  },
  "checks": [
    {
      "name": "vet",
      "status": "passed",
      "scope": "targeted",
      "scope_reason": "changed packages (1)",
      "duration_ms": 180
    },
    {
      "name": "test",
      "status": "failed",
      "scope": "targeted",
      "scope_reason": "changed packages + reverse importers",
      "duration_ms": 460,
      "failures": [
        {
          "file": "internal/diff/git_test.go",
          "line": 42,
          "symbol": "TestParsePorcelain",
          "message": "expected 3 files, got 2",
          "suggested_scope": "internal/diff",
          "raw_excerpt": "git_test.go:42: expected 3 files, got 2"
        }
      ]
    }
  ],
  "audit": {
    "false_negatives": [],
    "env_failures": []
  }
}
```

### Tests that did not run (`no_tests`)

A test check that exits 0 but executed **zero tests** (for example `vitest related` on a diff that only touches Playwright specs, `jest --findRelatedTests --passWithNoTests`, a Go package without test files, pytest "no tests ran", or `cargo test` with `running 0 tests`) is not coverage, so it is reported as `no_tests` instead of `passed`:

```json
{
  "name": "apps-web-test",
  "status": "no_tests",
  "scope": "targeted",
  "scope_reason": "no tests selected",
  "duration_ms": 912,
  "tests_run": 0
}
```

- Text output shows `[NO TESTS]`; the GitHub format emits a `::warning`; SARIF gets a `quench/no-tests` warning result.
- Exit codes and the overall `status` are unchanged (`no_tests` is not a failure), but the check is counted in `summary.no_tests`, not in `summary.passed`.
- `tests_run` (tests executed, passed or failed) and `skipped_tests` (skipped, ignored or todo) are added to test checks when the output carries evidence. Parsers: `go test -json`, vitest, jest, pytest, `cargo test`, nextest, `node --test`. When the output cannot be parsed (plain `go test` without `-json`, bun, JUnit, custom runners) `tests_run` is omitted and the check stays `passed`; quench never reports 0 without evidence. Lint, typecheck and build checks never carry `tests_run`.
- pytest exit code 5 ("no tests ran" / "deselected" summary) is reported as `no_tests`, not `failed`, because a narrowed scope can legitimately select nothing. Any other non-zero exit, or exit 5 without that evidence, stays `failed`.
- A run where every test was skipped (e.g. `t.Skip` on a missing env var) also reports `no_tests`, with `skipped_tests` showing why.
- `--audit` treats a `no_tests` narrow result like a pass (a full-suite failure behind it is a false negative), and `quench stats` reports `no_tests_checks` separately instead of counting them as verified coverage.

Skipped checks are collapsed by default (CLI `--json`, MCP `verify_changes`): `checks` lists only checks that ran, and the skipped ones appear as a count and names, so a docs-only diff stays a few hundred bytes. `summary.skipped` is unchanged, and `output_stats.report_bytes` / `reduction_pct` describe the compact report.

```json
"summary": { "total_checks": 15, "passed": 0, "failed": 0, "skipped": 15 },
"checks": [],
"skipped_checks": { "count": 15, "names": ["vet", "test", "lint"] }
```

Pass `--full` (CLI) or `compact: false` (MCP) to get one full object per skipped check, with `skip_reason`, instead. Failures, `[ENV]` hints, `no_tests` and scope reasons are never collapsed. Text output still lists skipped checks unless `--compact` is given.

When `--audit` (or MCP `audit: true`) is enabled, the optional `audit` object reports missed full-suite failures in `false_negatives` (with `narrow_reason`) and missing-tool or environment failures in `env_failures` (`[ENV]`).

---

## GitHub Action

Run diff-aware verification directly in pull requests with inline annotations:

```yaml
- uses: actions/checkout@v4
  with:
    fetch-depth: 0
- uses: akhanatoon/quench@v0.6.6
  with:
    base: ${{ github.event.pull_request.base.sha }}
    format: github
    changed-lines-only: "true"
```

---

## Optional `quench.yaml` (Including Monorepos)

`quench` works with zero configuration for Go, Node/TypeScript, Python, and Rust repositories. For custom checks, monorepo `working_dir` scopes, or air-gapped network execution, run `quench init`:

```yaml
version: 1
mode: docker # docker | local
sandbox:
  image: node:22-alpine
  idle_timeout: 30m
  network: bridge # bridge | none
  user: nonroot   # optional: "nonroot" (65532:65532) or "uid:gid" with writable /tmp caches
  sync_deps: true
  node_modules: auto # auto | host | volume: container-owned node_modules volumes (auto = volume on Windows/macOS hosts)
  memory: 1g      # optional hard cap for the warm container
  cpus: "2"       # optional CPU cap
  cache_paths:
    - /root/.npm
    - /workspace/node_modules
default_timeout: 120s # optional: default per-check timeout (default 120s)
max_parallel: 2   # optional: max concurrent checks per wave (0 = unlimited)
default_retries: 0 # optional: retry count (0-3) for test checks that omit retries
checks:
  - name: web-typecheck
    kind: typecheck
    working_dir: apps/web
    command: "npx tsc --noEmit"
    scope: project
    parser: tsc
    timeout: 45s
    extensions: [".ts", ".tsx"]
  - name: api-test
    kind: test
    working_dir: services/api
    command: "go test -json {{packages}}"
    scope: changed_packages
    stack: go
    parser: go-test
    retries: 1
    env:
      CGO_ENABLED: "1"
    extensions: [".go"]
```

#### Per-check `env` and `mode`

- `env:` is a map of environment variables for that check, applied in both local and Docker execution (`docker exec -e`). Check env overrides inherited env (and a leading `NAME=value` command prefix on Windows `--local`). Values are taken literally: there is no `${VAR}` expansion, so quench never reads host variables into a check. Names must match `[A-Za-z_][A-Za-z0-9_]*`; an unquoted scalar such as `COUNT: 2` is read as the string `"2"`. Env is part of the result-cache key (changing it invalidates cached passes) and values are never printed in reports; keep real secrets out of `quench.yaml` regardless.
- `mode: auto|local|docker` picks where one check runs (default `auto` = follow the run). `mode: local` runs the check on the host even when the run uses Docker, so a check that needs a host tool (for example Python + PyYAML for a manifest script) can stay local while the rest run in the container; the Docker container is not started when every selected check is `mode: local`. `mode: docker` pins a check to the container; if Docker is unavailable the run fails with the Docker error instead of silently running on the host. When the run itself is local (`--local` or top-level `mode: local`), `--local` wins: the check runs locally and its result carries `note: "mode: docker ignored, the run is local"`. A check that ran on a different sandbox than the run reports `sandbox: "local"`.

```yaml
checks:
  - name: go-race
    command: "go test -race ./..."
    scope: project
    env:
      CGO_ENABLED: "1"
  - name: manifest
    command: "python scripts/check_manifest.py"
    scope: project
    mode: local
```

For a Rust Cargo workspace, scope checks to changed crates and their transitive workspace dependents (`-p` per crate):

```yaml
checks:
  - name: rust-test
    kind: test
    command: "cargo test {{crates}}"
    scope: changed_crates
    stack: rust
    retries: 1
    extensions: [".rs"]
```

### Node `node_modules` in Docker bind mode

A bind-mounted workspace exposes the host's `node_modules`. When it was installed on Windows or macOS it holds binaries for another platform (`Cannot find module @rollup/rollup-linux-x64-musl`). With `sandbox.node_modules: auto` (default) quench masks the `node_modules` of the root and of every Node workspace with a container-owned named volume (`quench-nm-<project hash>-<workspace>`) on non-Linux hosts and installs dependencies inside the container (`npm ci` / `pnpm` / `yarn` by lockfile; the install re-runs when a lockfile changes). Use `volume` to opt in on Linux, `host` to keep the host's `node_modules`. A host `node_modules` directory may stay empty after the first run (the mount point). If a check still fails with a platform-binary error it is reported as `[ENV]`, not as a code failure. A bind mount of a Windows drive (`C:\`, `/mnt/c/...`) is also slow (9p); `quench doctor` warns about it, and `sandbox.workspace_mode: copy` or `--local` avoid it.

---

## License

MIT © [Akhanatoon](https://github.com/akhanatoon)
