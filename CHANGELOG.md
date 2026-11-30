# Changelog

All notable changes to `quench` are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.6.6] - 2026-11-30

Driven by the Veripod field scorecard: per-check `mode` and documented per-check `env`, a real Docker smoke test that gates releases, and compact JSON by default.

### Changed
- **`--json` and MCP `verify_changes` collapse skipped checks** (field report: a docs-only diff with 15 skipped checks produced 4.8 KB of JSON, and a small Node diff had `report_bytes` larger than `raw_bytes`). Skipped checks are no longer listed in `checks`; they appear as `skipped_checks: {count, names}`. MCP already omitted them by default; the CLI `--json` now does the same. Breaking for consumers that read skipped entries from `checks` (use `summary.skipped` / `skipped_checks`, or pass `--full` / `compact: false`). Text output is unchanged.
- `output_stats.report_bytes` and `reduction_pct` are computed from the compact report that is actually emitted.

### Added
- Per-check `mode: auto|local|docker` in `quench.yaml`. `mode: local` runs a single check on the host while the rest of a Docker run stays in the container (for tools missing from the image); the container is not started when every selected check is `mode: local`. `mode: docker` never falls back silently; under `--local` the check runs locally and reports `note: "mode: docker ignored, the run is local"`. Checks that ran on another sandbox than the run report `sandbox`. `mode` is part of the result-cache key. Invalid values fail config validation.
- Documented the per-check `env:` map (for example `CGO_ENABLED: "1"` for `-race`, no command prefix needed): applied in local and Docker execution, overrides inherited env, literal values (no `${VAR}` expansion), part of the result-cache key, never printed in reports.
- `quench run --full` keeps every skipped check object in JSON output.
- **Docker smoke gate** (`scripts/docker-smoke.sh`, fixtures in `testdata/smoke/`): runs the live sandbox tests (`QUENCH_LIVE_DOCKER=1`) and an end-to-end `quench run --json` in real Docker mode for a Go and a Node project, asserting a passing change exits 0 with the test check `passed` in Docker, and a breaking change exits 1 with `failed` and a parsed failure. It runs as the `docker-smoke` job in CI and is a required `needs:` of the release job, so a tag whose smoke fails does not publish (v0.6.3 shipped a panic on every Docker-mode run because CI only used a fake docker). It is also runnable locally.

## [0.6.5] - 2026-11-30

Driven by a field report from a Windows + WSL2 Docker monorepo (Veripod, 20+ runs, no false negatives): checks that ran zero tests no longer read as passed, and Docker bind mode no longer runs Linux containers against host-platform `node_modules`.

### Fixed
- **A test check that ran zero tests was reported as `passed`** (field report: a diff touching only Playwright `*.spec.ts` files gave `vitest related` → `passed` while no test ran, a silent false negative; same for `jest --passWithNoTests`, Go packages without test files or with an empty `-run` match, pytest "no tests ran", and `cargo test` with `running 0 tests`). Such checks now report status `no_tests` (`scope_reason: "no tests selected"`, text `[NO TESTS]`, GitHub `::warning`, SARIF `quench/no-tests`). Exit codes and the overall `status` are unchanged; `summary.no_tests` counts them separately from `summary.passed`.
- **pytest exit 5 (no tests collected) was reported as a failed check.** With "no tests ran"/"deselected" output as evidence it is now `no_tests` (and is not retried); other non-zero exits stay failed.
- `--audit` now treats a `no_tests` narrow result as a miss when the full suite fails, and `quench stats` reports `no_tests_checks` instead of counting them as coverage.
- **Docker mode on a non-Linux host ran against the host's `node_modules`** (win32 binaries): vitest died with `Cannot find module @rollup/rollup-linux-x64-musl` and the check was reported as a code failure. In bind mode every Node workspace's `node_modules` (root and each package with a `package.json`) is now masked by a container-owned named volume (`quench-nm-<project hash>-<workspace>`) and dependencies are installed inside the container. New `sandbox.node_modules: auto|host|volume` (default `auto` = `volume` on Windows/macOS hosts, `host` on Linux); the container is recreated when it changes (label `quench.node_modules`). The volumes are removed by `quench warm down --purge-cache`.
- **`sync_deps` was a silent no-op for Node workspaces below the repository root**: the install command and lockfile hash only looked at the root. Subdirectory workspaces with their own lockfile (or a repo without a root `package.json`) are now installed (`cd <dir> && npm ci`...) and their manifests are part of the dependency hash.
- **Platform-binary errors are environment errors, not code failures**: `Cannot find module @rollup/rollup-*`, `You installed esbuild for another platform`, and missing native bindings of `@swc/core`, `@next/swc-*`, `lightningcss`, `sharp`, `@parcel/watcher`, `@tailwindcss/oxide` are reported as `[ENV]` (even when the runner wraps them in a parsed test failure) with the hint "host node_modules built for another platform; use --local or let quench install deps in the sandbox (sandbox.node_modules: volume)".

### Added
- Per-check `tests_run` (omitted when the output cannot be parsed) and `skipped_tests` for test checks, from `go test -json`, vitest, jest, pytest, `cargo test`, nextest and `node --test`. Go tests that `t.Skip` are now visible as `skipped_tests`; a run where every test skipped is `no_tests`.
- `quench doctor` warns when Docker bind mode would mount a Windows drive path (`C:\`, `/mnt/<letter>/`, slow 9p) of a repository with Node workspaces, suggesting `sandbox.workspace_mode: copy`, `sandbox.node_modules: volume` or `--local`.

## [0.6.4] - 2026-11-30

Driven by narrow-selection field checks on a `go.work` monorepo (kustomize) and a TS monorepo (TanStack/query), and by warm Docker latency measurements on Linux.

### Documentation
- README: replaced the unmeasured `0ms` cold-setup claim with measured warm Docker latency (first run, warm run, lockfile change) and added the false-negative field check results.
- CHANGELOG 0.6.2: the "independent audit" was a model-based code review; wording corrected.

### Fixed
- **Docker mode could not write to a host-owned workspace on Linux**: the container ran as root with `--cap-drop ALL` (no `CAP_DAC_OVERRIDE`), so writes into a bind-mounted workspace owned by the host user (uid 1000) failed unless the clone was chowned to root. On Linux hosts with a bind-mounted workspace the container now runs as the host `uid:gid` (still `--cap-drop ALL`), with HOME and Go/npm/pip/cargo/XDG caches under `/tmp`, cache volumes chowned once by a throwaway helper container, and an existing container of another user recreated (label `quench.user`). An explicit `sandbox.user` still wins; macOS/Windows Docker Desktop and copy mode keep root. corepack shims (pnpm/yarn) go to `/tmp/quench-bin` so non-root setup works.
- **`quench init` picked the Docker image straight from the `go` directive** (`go 1.15` gave `golang:1.15-alpine`, which cannot build current dependencies). The directive is a minimum: the image is now the highest of the directive, a `toolchain` line, and the default 1.24.
- **Docker mode panicked on every run** (v0.6.3 regression): the docker exec path built `multiWriter` without the mutex added for the local data-race fix (nil pointer in `sync.Mutex.Lock`). Both paths now use one `newTeeWriters` constructor, so a writer without its mutex cannot be built; covered by a fake-docker exec test and a concurrent writer test (run under `-race`).
- **Warm container name conflict** (`Conflict. The container name "/quench-warm-..." is already in use`): when the container existed but inspect missed it (concurrent runs, transient inspect failure) quench tried `docker run` again. It now re-inspects and reuses a running container, `docker start`s a stopped one, recreates it only when image or workspace mode changed, and falls back to create if the container vanishes between inspect and start.
- **Full-scope Go runs in `go.work` repos without a root `go.mod`** (critical manifest change, `quench run --audit` forced full pass and baseline): `{{packages}}` expanded to `./...`, which fails with `directory prefix . does not contain modules listed in go.work`. It now lists each existing `use` module (`./api/... ./kyaml/...`). Single-module repos and go.work roots with a `go.mod` are unchanged.
- **Cross-module changes in `go.work` repos**: a Go check with `working_dir: <module>` and `scope: changed_packages` reported `skipped: no changed files under <module>` when the change was in another workspace module it imports (false negative found on kustomize: edit in `kyaml`, tests in `api`, `cmd/config`, `kustomize` skipped). The check now runs on the packages under its own `working_dir` that transitively import the changed packages (relative to `working_dir`); modules with no dependency on the change stay skipped; an unreadable `go.work` over-selects to the full scope.
- **`quench init` in `go.work` repos without a root `go.mod`** generated checks only for modules named like common folders (e.g. `api`); it now emits per-module checks for every existing `use` module.

## [0.6.3] - 2026-11-29

Driven by a field audit on real repositories (cobra, click, changesets; 36 mutation cases plus 226 extra mutants, no real false negatives found).

### Added
- **Audit baseline**: `--audit` re-runs false-negative candidates in a temporary `git worktree` of the base ref (or `HEAD`). Failures already present at the base move to `preexisting_failures` instead of being reported as false negatives; unparsed failures stay false negatives marked `baseline_unverified`. Local runs only (Docker runs report `baseline: skipped`). Opt out with `--no-audit-baseline` or MCP `audit_baseline: false`. `quench stats` counts pre-existing failures separately.
- **`quench version`** subcommand.

### Fixed
- **`quench init` in JS monorepos** with a root Vitest/Jest runner generates one root related-tests check instead of a test check per package; per-package typecheck/lint checks are kept, and packages with their own runner or config keep their tests.
- **Untracked `quench.yaml`** right after `quench init` no longer forces the full suite on every run (only when no quench config is tracked yet).
- **`quench init` warns** about checks whose program is not on `PATH`.
- **Data race** on the combined output buffer of local runs (stdout and stderr writers).

## [0.6.2] - 2026-11-29

Hardening release: model-based code reviews (Gemini Neon, then Codex Terra and Sonnet cross-reviews) found scope-narrowing paths that could skip a check that should have run. Each was reproduced with a test and fixed; the resolver now over-selects in these cases.

### Fixed
- **Python**: A convention match no longer suppresses the conservative fallback for dynamically loaded modules; string references (`importlib.import_module`, slash paths, `python -m`) are followed from all files and through importers; packaging entry points count as dynamic loading; `test/` directories and changed `__init__.py` fall back to the full directory; an empty fallback never becomes a skip.
- **Environmental classification**: Missing npm scripts, npm missing-module lines and missing repo-relative scripts (`./scripts/check.sh`) are real failures, no longer hidden as `[ENV]`.
- **Node workspaces**: Related-tests commands (`vitest related`, `--findRelatedTests`) run the full suite when a workspace dependency or shared external file changed; dependency narrowing keeps only affected test files and runs full when it reaches test setup/config files or no tests; tsconfig `paths` aliases into other packages link importers; the root `package.json` takes part in the dependency graph; external imports propagate transitively and unresolved shared assets run full for packages that import outside their directory.
- **Lint on dependency changes** now runs (full) instead of skipping, so type-aware rules see the change. Set `skip_on_dependency_change: true` on a check to keep the old behavior.
- **Rust workspaces**: The root package owns only `src/`, `tests/`, `benches/`, `examples/`, `build.rs`, `Cargo.toml` and `README*`; files outside every member (and docs referenced by `include_str!`/`include_bytes!`) run the full suite; `clippy.toml`, `rustfmt.toml` and `deny.toml` are critical; `**` member globs expand; `[patch.*]` entries (including renamed `package =` deps) and dotted or quoted `[workspace.dependencies]` keys create edges.
- **Go**: Changed cgo/assembly/`.syso`/Fortran/SWIG sources run the full suite; local `replace X => ./dir` directives (including Windows-style paths) map modules so importers are selected.

## [0.6.1] - 2026-11-29

### Fixed
- **Windows `--local` env prefixes**: Commands like `CGO_ENABLED=1 go test -race ./...` now run on Windows; leading literal `NAME=value` assignments are applied to the process environment (values with shell syntax are left to the shell).
- **Audit noise from missing tools**: Failures with no parsed test failures that match tool-missing signatures (exit 127/9009, "not recognized", `sh: … not found`, missing `node_modules/.bin`, `-race requires cgo`, missing `pytest`) are marked `environmental` (`[ENV]` with a hint) and reported as `env_failures` instead of false negatives. Exit codes are unchanged.
- **Audit `narrow_reason`** is always present on false-negative findings.

## [0.6.0] - 2026-11-29

This is the first architecture-level release after the 0.1.x series. Versions `v0.2.0`–`v0.5.3` were early tags that remain retracted and are recorded in the Go checksum database, so they cannot be reused; the series continues at `v0.6.0`.

### Added
- **Concurrent MCP server**: Requests are handled concurrently (up to 4 tool calls at once), so `ping` and other calls answer while a long `verify_changes` runs.
- **MCP cancellation**: `notifications/cancelled` stops the request and kills its process tree — locally via process groups (Unix) or `taskkill /T` (Windows), and inside the shared warm Docker container via a tracked pid and `/proc` descendant walk, without touching other runs. Dead clients and stdin EOF (after a 30 s drain) cancel in-flight work; duplicate in-flight request ids are rejected.
- **MCP progress**: Requests with a `progressToken` receive per-check `notifications/progress` (`test: passed (1.2s)`), never after the final response.
- **New MCP tools**: `explain_scope` (resolver dry run: per-check scope, reason, command, target tests — nothing executes) and `get_last_report`.
- **Check retries & flaky detection**: `retries` / `default_retries` (0–3) and `quench run --retries N` re-run failing test-kind checks only (never lint/typecheck/build, timeouts, or cancellations). A fail-then-pass is reported as a flaky pass (`[PASS~]`, GitHub `::warning`) with the first attempt's failures kept; flaky runs are never memoized; `quench stats` lists the most flaky checks.

### Changed
- **Partial runs are not cached**: Cancelled runs skip the memo cache and history.

## [0.1.7] - 2026-11-29

### Added
- **Python import graph**: Test selection follows real imports (absolute, relative, `from a.b import c`, `__init__` re-exports) transitively across src layouts, using a tokenizer that ignores strings, comments, and docstrings. Tests that reference a module by string (`importlib.import_module`, `mock.patch("app.x")`, `pytest_plugins`) are selected too.
- **Seven new parsers**: `pyright` (JSON and text, separate from `mypy`), `biome`, `oxlint`, `nextest` (cargo-nextest), `node-test` (`node --test` TAP), `bun-test`, and `junit-xml` (JUnit reports from Maven, Gradle, and `dotnet test`).

### Changed
- **Parser selection by argv**: Commands are tokenized (segments, quotes, env assignments, wrappers such as `npx`, `pnpm --filter … exec`, `uv run`, `sh -c`, `docker run`) instead of substring-matched, so paths like `/opt/tscripts/run.sh` no longer pick the `tsc` parser.
- **`conftest.py` scoping**: A nested `conftest.py` selects only the tests under its directory; a root-level one still runs the full suite. `tox.ini` and `setup.cfg` are now critical files.
- **Conservative Python skips**: An unimported module skips its tests only when no dynamic loading is plausible (Django settings/migrations, `pytest_plugins`, string references all fall back to running the test directory).

### Fixed
- **CRLF tool output**: All parsers normalize Windows line endings before parsing.

## [0.1.6] - 2026-11-29

### Added
- **Node/TS workspace package graph**: Workspaces are discovered from `package.json` `workspaces` and `pnpm-workspace.yaml` (full glob support: mid-path `*`, `**`, braces, negations). Bare imports of workspace packages (`@scope/pkg`, `@scope/pkg/sub`) resolve to package sources, and a change in a dependency package now selects the checks of every dependent package instead of being skipped.
- **Check `kind` (`test`, `lint`, `typecheck`, `build`)**: Explicit check intent replaces the check-name heuristic for reverse-importer test expansion; checks without `kind` keep the legacy behaviour. Type-check/build checks run full on dependency changes; test checks run the dependent package's importers.
- **tsconfig `extends` chains**: Path aliases are inherited through relative `extends` (string or array), with `baseUrl` resolved against the declaring file.
- **Rust cargo workspaces (`scope: changed_crates`, `{{crates}}`)**: Workspace repos run `cargo check`/`cargo test` only for the changed crates plus their transitive workspace dependents (`-p` per crate), parsed from `Cargo.toml` without requiring `cargo` on the host. Any file inside a member crate maps to that crate.
- **Go `go.work`**: Reverse importers are discovered across all modules listed in `go.work`.

### Changed
- **Critical files**: Root-level Node tool configs (`eslint.config.*`, `vitest.config.*`, `jest.config.*`, `turbo.json`, `nx.json`, `.npmrc`, `tsconfig*.json`), package-local `tsconfig`/`jsconfig` files, `rust-toolchain(.toml)` and `.cargo/config(.toml)` trigger full suites for the affected checks.
- **Related-tests commands** (`vitest related`, `--findRelatedTests`) run the full suite when a workspace dependency changed.

## [0.1.5] - 2026-11-29

### Added
- **Audit mode (`quench run --audit`, MCP `verify_changes` `audit: true`)**: Runs a forced full-suite pass after the diff-scoped run and reports checks the scoped run missed as `false_negatives` (with line-independent failure fingerprints). Skips caused by a failed dependency or `--fail-fast` are not counted. The exit code stays that of the diff-scoped run.
- **Per-check scope in reports**: Every check result carries `scope` (`targeted`, `full`, `skipped`) and `scope_reason` (e.g. `critical file modified: go.mod`).
- **Richer local telemetry & `quench stats`**: History records per-check status, scope, duration, and failure fingerprints plus a hash of the changed-file set (never paths). `quench stats` reports audited runs, false negatives, scope counts, and full-suite trigger reasons.

### Changed
- **History rotation**: `history.jsonl` rotates to `history.1.jsonl` at 5 MiB; rotation is skipped (never losing the record) if another process holds the file.
- **Memo cache key**: Bumped so cached reports without scope fields are not reused.

## [0.1.4] - 2026-11-29

### Added
- **MCP `verify_changes` config & timeout (`config`, `timeout`)**: The `verify_changes` tool accepts `config` (a path or `ref:path`, read via git like `--config`) and a per-call `timeout`, so agents can verify against another branch's config without file copying.
- **Local run telemetry & `quench stats`**: CLI and MCP runs record compact local history (never uploaded), and the new `quench stats` command summarizes run counts, pass rates, and durations.
- **Python `src` layout detection**: The diff resolver reads `pyproject.toml` (`[tool.setuptools.packages.find] where`, `[tool.setuptools.package-dir]`, `[tool.hatch.build.targets.wheel] packages`) and falls back to `src/`, so changed files under `src/` map to the right Python tests (fixes #6).
- **Contributor & security docs**: Added `CONTRIBUTING.md`, `SECURITY.md`, and GitHub issue/PR templates.

### Changed
- **`quench init` ergonomics**: Generated `quench.yaml` now emits `default_timeout: 120s` and hints for the v0.1.3 features (`--config ref:path`, `checks[].env`, `--timeout`).

## [0.1.3] - 2026-11-27

### Added
- **Load config from any git ref (`--config origin/main:quench.yaml`)**: `quench run` and `quench doctor` accept `--config <path | ref:path>`, reading `quench.yaml` directly from git via `git show` so older branches and worktrees need zero manual file copying (`Q-008`).
- **Per-check environment variables (`checks[].env`)**: Declare `env: { CGO_ENABLED: "1" }` directly on checks in `quench.yaml`; forwarded to both `--local` and warm Docker `exec -e`, and hashed into memoization cache keys (`Q-005`).
- **`DOCKER_HOST` context override warning**: `quench doctor` (`docker-env` `[WARN]`) and `quench run` (Docker mode `stderr`) warn clearly when `DOCKER_HOST` overrides the active Docker context (`Q-003`).
- **Orphan worktree container GC**: `quench warm gc` (and automatic background GC) immediately removes managed warm containers (and copy-mode workspace volumes) whose `quench.project_dir` no longer exists on disk (`Q-009`).
- **Monorepo timeout ergonomics (`default_timeout` & `--timeout`)**: Bumped default per-check timeout from `60s` to `120s`, added top-level `default_timeout` in `quench.yaml`, and added `quench run --timeout <duration>` (`Q-001`).

## [0.1.2] - 2026-11-26

### Added
- **Non-root Docker sandbox execution (`sandbox.user: "nonroot"`)**: Maps `nonroot` to `--user 65532:65532` and redirects `HOME`, `GOPATH`, `GOCACHE`, `GOMODCACHE`, `npm_config_cache`, `PIP_CACHE_DIR`, and `CARGO_HOME` to writable `/tmp/quench-*` directories whenever a custom `sandbox.user` is configured.
- **Reusable GitHub Action (`action.yml`)**: Composite action (`uses: akhanatoon/quench@v0.1.2`) that downloads the release binary, verifies its SHA-256 against `checksums.txt`, and runs diff-aware verification with GitHub Actions `::error`/`::warning` annotations.
- **Homebrew tap & formula generator (`scripts/render-homebrew-formula.py`)**: Stdlib-only Python script that renders `Formula/quench.rb` for `akhanatoon/homebrew-tap` directly from release `checksums.txt` across `darwin`/`linux` (`arm64` + `amd64`).
- **Launch kit & real monorepo benchmarks (`docs/LAUNCH.md`, `README.md`)**: Documented real polyglot monorepo verification benchmarks (41.4s / 43.5 KB full suite vs 4.13s / 702 B compact `quench` JSON — ~10x faster, 97.3%–98.4% log reduction).

## [0.1.1] - 2026-11-26

### Added
- **Auto-fix mode (`quench run --fix` / MCP `fix: true`)**: Runs check `fix_command` (`gofmt -w`, `golangci-lint --fix`, `eslint --fix`, `ruff check --fix`) before verification and bypasses memo cache.
- **Compact report mode (`quench run --compact`, enabled by default in MCP `verify_changes`)**: Omits skipped checks from `checks` while preserving `summary.skipped`, cutting monorepo JSON payloads by 60–80%.
- **TypeScript `tsconfig.json` / `jsconfig.json` path alias resolution**: Parses JSONC comments and `baseUrl`/`paths` (`@/*`, `@components/*`) in the transitive JS/TS reverse-importer graph.
- **`sandbox.copy_exclude` & `quench warm status --all`**: Custom glob exclusions (in addition to default `.env*`, `*.key`, `*.pem` exclusions) for remote Docker `copy` mode, plus a daemon-wide managed warm container table.
- **`passed_with_filtered` status**: Distinct status (CLI `[PASS*]`, GitHub Actions `::warning`) when `--changed-lines-only` suppresses legacy out-of-diff linter diagnostics.

### Fixed
- **Go proxy retraction (`retract [v0.2.0, v0.5.3]`)**: Retracted pre-hardening tags from `proxy.golang.org` so `go install github.com/akhanatoon/quench/cmd/quench@latest` resolves cleanly to `v0.1.1+`.
- **Real Veripod monorepo field fixes**: Strip Windows `vet.exe:` prefix, parse Go 1.24+ `ImportPath`/`FailedBuild` JSON events, prefix `Failure.File` with `working_dir`, use `npx --no-install` with actionable `npm ci` hint, and hash real project toolchain versions / Docker image digests in memo cache keys.

## [0.1.0] - 2026-11-26

Initial public alpha release of `quench` — a single-binary Go CLI and native `stdio` MCP server for warm-sandbox, diff-aware code verification.

### Highlights
- **Zero-config & polyglot monorepo support**: Auto-detects Go, Node/TypeScript, Python, and Rust at the repository root and nested workspaces (`apps/*`, `services/*`, `packages/*`, `backend/`, `frontend/`, `web/`, `api/`, `src-tauri/`) with per-check `working_dir` and `image` overrides.
- **Diff-aware target & dependency resolution**: Tracks staged, unstaged, untracked, deleted (`--diff-filter=D`), and `--base <ref>` changes; expands Go packages with full cycle-safe transitive reverse-importers (`go/parser`), JS/TS 1-hop relative imports + Vitest/Jest related tests, Python filename + reverse-import tests, and Rust `cargo check`/`cargo test` crate checks.
- **Warm Docker sandbox & remote daemon support**:
  - Persistent per-repo / per-stack container pool (`quench-warm-<hash8>`) with named dependency cache volumes and lockfile-hashed auto-sync.
  - `workspace_mode: auto|bind|copy` automatically detects remote `DOCKER_HOST` / `docker context` endpoints and syncs via streaming `tar` without host bind mounts.
  - Container hardening (`--security-opt no-new-privileges:true --cap-drop ALL`, optional `sandbox.user`, `sandbox.memory`, `sandbox.cpus`, post-sync `network: none`) and automatic best-effort idle GC.
- **Execution engine & token-lean outputs**:
  - Topological `depends_on` DAG waves with `max_parallel` concurrency cap, `--fail-fast`, and POSIX single-quoted shell argument safety.
  - Parsers for Go (`go test -json`, `go vet`, `golangci-lint`), Node/TS (`tsc`, `eslint`, `vitest`, `jest`), Python (`ruff`, `mypy`, `pyright`, `pytest`), Rust (`cargo check/clippy --message-format=json`, `cargo test`), and generic fallback; capped at 10 unique failures with `output_stats` compression metrics.
  - Output formats: `text`, `json`, `sarif` (2.1.0), and `github` (`::error` annotations), plus linter-only `--changed-lines-only` git hunk filtering and env-aware auto-pruned memoization cache.
- **CLI & native `stdio` MCP server**:
  - Commands: `init`, `run`, `watch`, `warm`, `hook`, `bench`, `doctor`, and `mcp` (`install --client claude|codex|cursor|opencode`).
  - MCP tools (`verify_changes`, `sandbox_status`, `sandbox_reset`) confined to the startup workspace root by default (additional roots require explicit `--allow-dir` or `QUENCH_MCP_ALLOW_DIRS`).

[0.6.6]: https://github.com/akhanatoon/quench/releases/tag/v0.6.6
[0.6.5]: https://github.com/akhanatoon/quench/releases/tag/v0.6.5
[0.6.4]: https://github.com/akhanatoon/quench/releases/tag/v0.6.4
[0.6.3]: https://github.com/akhanatoon/quench/releases/tag/v0.6.3
[0.6.2]: https://github.com/akhanatoon/quench/releases/tag/v0.6.2
[0.6.1]: https://github.com/akhanatoon/quench/releases/tag/v0.6.1
[0.6.0]: https://github.com/akhanatoon/quench/releases/tag/v0.6.0
[0.1.7]: https://github.com/akhanatoon/quench/releases/tag/v0.1.7
[0.1.6]: https://github.com/akhanatoon/quench/releases/tag/v0.1.6
[0.1.5]: https://github.com/akhanatoon/quench/releases/tag/v0.1.5
[0.1.4]: https://github.com/akhanatoon/quench/releases/tag/v0.1.4
[0.1.3]: https://github.com/akhanatoon/quench/releases/tag/v0.1.3
[0.1.2]: https://github.com/akhanatoon/quench/releases/tag/v0.1.2
[0.1.1]: https://github.com/akhanatoon/quench/releases/tag/v0.1.1
[0.1.0]: https://github.com/akhanatoon/quench/releases/tag/v0.1.0
