# `quench` — Teknik Spesifikasyon (SPEC)

> *"Warm-sandbox, diff-aware verification for AI coding agents — in milliseconds, not CI minutes."*

## 1. Proje Özeti ve Hedef

**`quench`**, kodlama ajanlarının (Claude Code, Codex, Cursor, OpenCode, Antigravity vb.) push/PR öncesi kod değişikliklerini klasik CI/CD beklemeden **saniyeler içinde doğrulamasını** sağlayan, tek binary olarak dağıtılan açık kaynaklı Go aracıdır.

Metaforunu demircilikten alır: kor halindeki kodu sıcak bekleyen ocağa/suya (*warm sandbox*) batırıp anında sertliğini doğrular.

### Temel Değer Önerisi

1. **Diff-Aware:** Tüm projeyi değil, yalnızca `git diff` ile değişen dosyaların etkilediği lint, type-check ve testleri çalıştırır.
2. **Warm Sandbox + Lockfile Sync:** Her çalıştırmada sıfırdan imaj/ortam kurmak yerine arka planda hazır bekleyen sıcak (warm) Docker container üzerinde `exec` ile anlık çalışır; lockfile hash kontrolüyle yalnızca bağımlılıklar gerçekten değiştiğinde kurulum tetikler.
3. **Token-Dostu Çıktı:** Yüzlerce satırlık ham log yerine ajanın tek hamlede düzeltebileceği sıkıştırılmış JSON hata raporu (`file`, `line`, `symbol`, `message`, `suggested_scope`, `raw_excerpt`) döner.
4. **Çift Arayüz:** Hem insan/script için ergonomik CLI (`quench run`) hem kodlama ajanları için dizin-bağımsız (`project_dir` destekli) native **MCP Server (`stdio`)** sunar.

---

## 2. Teknoloji Yığını ve Dizin Yapısı

* **Modül:** `github.com/akhanatoon/quench`
* **Dil:** Go 1.23+
* **CLI Framework:** `github.com/spf13/cobra`
* **MCP Katmanı:** Hafif, sıfır-şişkinlikli JSON-RPC 2.0 `stdio` MCP sunucusu (`2024-11-05` / `2025-03-26` uyumlu)
* **Container Kontrolü:** `os/exec` üzerinden Docker CLI (`docker run/exec/inspect/rm/volume`) — sıfır bağımlılık şişkinliği, Colima / OrbStack / Docker Desktop / WSL2 / Linux tam uyumu
* **Konfigürasyon:** `gopkg.in/yaml.v3` (`quench.yaml`)

```text
quench/
├── cmd/quench/
│   └── main.go                 # Entrypoint
├── internal/
│   ├── config/
│   │   ├── config.go           # quench.yaml şeması, validasyon ve loader
│   │   └── detect.go           # Zero-config stack + dinamik imaj sürümü tespiti (Go, Node/TS, Python)
│   ├── diff/
│   │   ├── git.go              # Changed files (staged, unstaged, untracked, --base ref)
│   │   └── resolver.go         # Değişen dosyaları ilgili test/lint hedeflerine ve scope'a eşleme
│   ├── sandbox/
│   │   ├── sandbox.go          # Interface: EnsureWarm, Exec, Status, Reset, Teardown
│   │   ├── docker.go           # Warm container havuzu, cache volume ve lockfile hash senkronizasyonu
│   │   └── local.go            # Docker yoksa/istenmezse host fallback modu
│   ├── runner/
│   │   ├── runner.go           # Paralel/sıralı check orkestratörü + context timeout
│   │   └── types.go            # CheckResult, Failure, RunReport struct'ları
│   ├── parser/
│   │   ├── parser.go           # Parser registry + 10 benzersiz hata limiti (truncation)
│   │   ├── golang.go           # go test -json, go vet, golangci-lint parser
│   │   ├── node.go             # tsc, eslint, vitest/jest parser
│   │   ├── python.go           # ruff, mypy/pyright, pytest parser
│   │   └── generic.go          # Fallback (son N anlamlı hata satırı + file:line çıkarımı)
│   ├── mcp/
│   │   └── server.go           # stdio MCP sunucusu (verify_changes, explain_scope, get_last_report, sandbox_status, sandbox_reset)
│   └── cli/
│       ├── root.go             # Global bayraklar (--dir / -C)
│       ├── run.go              # quench run
│       ├── warm.go             # quench warm [up|down|status|gc]
│       ├── init.go             # quench init
│       └── mcp.go              # quench mcp
├── testdata/                   # Örnek Go, TS, Python mini repoları (integration test)
├── .goreleaser.yaml            # Linux / macOS / Windows tek binary paketleme
├── .github/workflows/          # CI & Release otomasyonu
├── SPEC.md
├── go.mod
└── README.md
```

---

## 3. Çekirdek Modül Spesifikasyonları

### 3.1. Zero-Config Stack & Dinamik İmaj Sürümü Tespiti (`internal/config`)

Kullanıcı `quench.yaml` oluşturmasa bile proje köküne bakarak hem kontrolleri hem de projeyle uyumlu container imaj sürümünü otomatik çıkarır:

| Tespit Edilen Dosya | Sürüm Kaynağı | Varsayılan İmaj | Varsayılan Kontroller (Diff-Aware) |
| --- | --- | --- | --- |
| `go.mod` | `go 1.xx` satırı | `golang:<ver>-alpine` (yoksa `golang:1.24-alpine`) | `go vet {{packages}}`, `go test -json {{packages}}` |
| `package.json` (+ `tsconfig.json`) | `.nvmrc`, `.node-version`, `engines.node` | `node:<ver>-alpine` (yoksa `node:22-alpine`) | `tsc --noEmit`, `eslint {{files}}`, `vitest/jest related {{files}}` |
| `pyproject.toml` / `requirements.txt` | `.python-version`, `requires-python` | `python:<ver>-slim` (yoksa `python:3.12-slim`) | `ruff check {{files}}`, `pytest {{tests}}` |

Opsiyonel `quench.yaml` şeması:

```yaml
version: 1
mode: docker # docker | local
sandbox:
  image: node:22-alpine
  idle_timeout: 30m
  network: bridge # bridge | none (kurulum sonrası izole doğrulama için)
  sync_deps: true # lockfile hash değiştiğinde otomatik kurulum
  cache_paths:
    - /root/.npm
    - /workspace/node_modules
checks:
  - name: typecheck
    command: "npx tsc --noEmit"
    scope: project # project | changed_files | changed_packages | changed_crates | mapped_tests
    parser: tsc    # auto | go-test | go-vet | golangci-lint | tsc | eslint | biome | oxlint | vitest | jest | node-test | bun-test | ruff | mypy | pyright | pytest | nextest | rust-test | rust-cargo | junit-xml | generic
    timeout: 30s
  - name: lint
    command: "npx eslint {{files}}"
    scope: changed_files
    extensions: [".ts", ".tsx", ".js", ".jsx"]
    skip_on_dependency_change: false # lint only; true skips dependency-only changes
    # env: {CGO_ENABLED: "1"}   # per-check env, literal values
    # mode: auto                 # auto | local | docker (per-check sandbox)
  - name: test
    command: "npx vitest related --run {{files}}"
    scope: changed_files
    extensions: [".ts", ".tsx", ".js", ".jsx"]
```

### 3.2. Diff Motoru (`internal/diff`)

* **Varsayılan davranış:** `git status --porcelain -uall` + `git diff --name-only` + `git diff --cached --name-only` birleştirilir, silinmiş dosyalar filtrelenir ve çalışma dizinindeki tüm aktif değişiklikler normalize edilmiş göreli yollarla (`/` ayraçlı) döner.
* **`--base <ref>` modu:** `git diff --name-only --diff-filter=ACMRTUXB <ref>...HEAD` ile çalışma ağacı değişiklikleri birleştirilir.
* **Eşleştirme kuralları:**
  * **Go (`{{packages}}`):** Değişen `.go` dosyalarının dizinleri benzersiz Go paket yollarına (`./internal/diff`, kök için `.`) çevrilir.
  * **go.work:** Çalışma dizinindeki `go.work` dosyasının `use` modülleri birlikte taranır; değişen paketi doğrudan veya dolaylı içe aktaran diğer modül paketleri de `./app/pkg` gibi göreli yollarla seçilir.
  * **Rust workspaces (`{{crates}}`):** Kök `Cargo.toml` içinde `[workspace]` varsa `changed_crates` kapsamı, değişen veya silinen Rust dosyasının crate'ini ve ona bağımlı workspace üyelerini sıralı `-p 'name'` argümanlarına çevirir. Üyeler, `exclude` ve workspace içi bağımlılıklar manifestlerden metinsel olarak okunur; host üzerinde Cargo gerekmez. Kök manifest, lockfile, toolchain veya `.cargo/config(.toml)` değişiklikleri ve üyeler dışındaki Rust dosyaları tüm kapsamı çalıştırır; tek crate projeler `project` kapsamını korur.
    * Kök paket (`Dir: "."`) yalnız `src/`, `tests/`, `benches/`, `examples/`, `build.rs`, `Cargo.toml` ve kök `README*` dosyalarının sahibidir; diğer üye dışı dosyalar tüm kapsamı çalıştırır (`file outside workspace members: <dosya>`). Yalnız belge/CI dosyaları (`*.md`, `docs/**`, `.github/**`, `LICENSE*`, `.gitignore`, `.editorconfig`) atlanır. `clippy.toml`, `rustfmt.toml`, `deny.toml` (ve nokta önekli biçimleri) kritik dosyadır.
    * `members`/`exclude` içindeki `**` desenleri dizin yürüyüşüyle çözülür (en çok 8 derinlik; `target`, `node_modules`, nokta dizinleri atlanır). `[patch.*]` ile üyeye yönlendirilen bağımlılıklar ve `[workspace.dependencies]` içindeki noktalı anahtarlar (`alias.path`) bağımlılık kenarı üretir; çözümlenemeyen `[patch]` girdisi tüm kapsamı çalıştırır.
    * Go: `go.work` modülleri import yolu uzunluğuna göre eşleşir; yerel `replace X => ./dir` hedefleri X modülü olarak taranır. Bir Go modülünde `.c/.h/.cc/.cpp/.s/.S/.syso/.m` değişirse tüm kapsam çalışır (`non-Go source changed: <dosya>`).
  * **Node/TS (`{{files}}`):** Değişen kaynak dosyalar uzantı filtresinden geçirilerek doğrudan linter ve `vitest related --run` / `jest --findRelatedTests` komutuna aktarılır.
  * **Python (`{{tests}}`):** `foo/bar.py` değiştiyse `tests/test_bar.py`, `tests/foo/test_bar.py` veya aynı klasördeki `test_bar.py` varlığı kontrol edilerek eşleştirilir; doğrudan eşleşme yoksa en yakın test dizini veya `pytest` fallback'i devreye girer.
  * **Python import graph:** Değişen `.py` dosyaları için repo içi import grafiği (mutlak, göreli `from ..x import y`, `from pkg import sub`, `__init__.py` re-export'ları) metin olarak çözümlenir; transitif importer'lar BFS ile bulunur ve bunlardan test dosyası olanlar seçilir. Grafik tüm repoyu indeksleyebilirse ve repoda test varsa, hiçbir test değişen modülü import etmiyorsa check `no tests import the changed modules` ile atlanır; aksi halde eski dizin fallback'i sürer. `conftest.py` artık global kritik dosya değildir: iç içe bir `conftest.py` değişince/silinince yalnız altındaki testler seçilir; kök (repo kökü veya src kökü) `conftest.py`, `pytest.ini`, `tox.ini`, `setup.cfg`, `pyproject.toml` full-suite tetikler.
  * **Kritik dosya tetikleyici (`full_suite_triggered`):** `go.mod`, `go.sum`, `package.json`, `tsconfig.json`, `pyproject.toml`, `quench.yaml` değiştiyse kapsam otomatik olarak tüm projeye (`./...`, `.` vb.) genişletilir ve raporda `scope_reason` ile bildirilir.

### 3.3. Warm Sandbox Yöneticisi & Lockfile Sync (`internal/sandbox`)

* **Container Adlandırma:** Proje mutlak yolunun normalize edilmiş SHA256 ilk 8 karakteri ile `quench-warm-<hash8>`.
* **Yaşam Döngüsü:**
  1. `EnsureWarm()`: Container çalışıyor mu kontrol et (`docker inspect`). Durmuşsa `docker start`, yoksa `docker run -d --name quench-warm-<hash8> -v <repo>:/workspace -w /workspace ... <image> sleep infinity` ile başlat.
  2. **Platform-Güvenli Cache Volume:** Dil bazlı named volume'ler (`quench-cache-<hash8>-gomod`, `quench-cache-<hash8>-gocache`, `quench-cache-<hash8>-node-modules`, `quench-cache-<hash8>-npm`, `quench-cache-<hash8>-pip`, `quench-cache-<hash8>-venv`) bağlanır; böylece Windows/macOS host `node_modules`/`.venv` ile Linux container binary'leri birbirini ezmez ve indirilen paketler kalıcı olur.
  3. **Lockfile Hash Kontrolü (Otomatik Bağımlılık Güncelleme):** `go.sum`, `package-lock.json` / `pnpm-lock.yaml` / `yarn.lock`, `requirements.txt` / `pyproject.toml` / `uv.lock` dosyalarının SHA256 özeti hesaplanır ve container içindeki `/tmp/.quench-lockhash` ile karşılaştırılır. Yalnızca hash değiştiğinde (veya ilk kurulumda) ilgili kurulum komutu (`go mod download`, `npm ci || npm install`, `pip install -r ...`) çalıştırılır — sonraki tüm koşular sıfır kurulum süresiyle (`~30-80ms` exec overhead) çalışır.
  4. **İzolasyon:** Kurulum tamamlandıktan sonra doğrulama komutları isteğe bağlı olarak ağsız modda çalıştırılabilir (`sandbox.network: none`).
  5. **Temizlik (`gc`):** Son kullanım zamanı takip edilir; `quench warm gc` ile `idle_timeout` süresini aşan warm container'lar temizlenir.

### 3.4. Token-Dostu Parser & Çıktı Sözleşmesi (`internal/parser`)

**Parser seçimi (`parser: auto` veya boş):** Açık `parser:` değeri her zaman kazanır. Aksi halde komut argv olarak çözümlenir (alt-string araması yapılmaz): komut `&&`, `||`, `;`, `|` ile segmentlere bölünür, her segment tırnaklara saygı göstererek tokenlara ayrılır; baştaki `FOO=bar` atamaları ve sarmalayıcılar (`npx`, `bunx`, `pnpm [exec|dlx]`, `yarn`, `npm exec --`, `uv run`, `poetry run`, `python -m`, `go run`, `time`) atılır; ilk kalan token'ın basename'i (`.exe`/`.cmd` hariç) ve ilk alt komutu tabloyla eşlenir. Bilinen bir araca eşlenen **son** segment kazanır (`npm ci && npx vitest run` → `vitest`); hiçbiri eşlenmezse `generic`. Örn. `/opt/tscripts/run.sh` → `generic`.

| Komut | Parser |
|---|---|
| `go test` / `go vet` / `golangci-lint` | `go-test` / `go-vet` / `golangci-lint` |
| `tsc`, `vue-tsc` / `eslint` | `tsc` / `eslint` |
| `biome check\|lint\|ci` / `oxlint` | `biome` (`--reporter=json` veya metin) / `oxlint` (metin veya `--format json`) |
| `vitest` / `jest` / `node --test` / `bun test` | `vitest` / `jest` / `node-test` (TAP) / `bun-test` |
| `ruff` / `mypy` / `pyright`, `basedpyright` / `pytest` | `ruff` / `mypy` / `pyright` (`--outputjson` veya metin; yalnız `error`) / `pytest` |
| `cargo nextest` / `cargo test` / `cargo check\|clippy\|build` | `nextest` / `rust-test` / `rust-cargo` |
| `mvn`, `gradle`, `gradlew`, `dotnet test` | `junit-xml` |

`junit-xml`: komut çıktısı XML içeriyorsa doğrudan o parse edilir; içermiyorsa proje dizininde `target/surefire-reports/TEST-*.xml`, `build/test-results/**/*.xml` ve `**/junit*.xml` raporları taranır (derinlik ≤ 6, `node_modules`/`.git` atlanır, yalnız son 10 dakikada değişen dosyalar). Tüm parser çıktıları aynı `FinalizeFailures` hattından (yol normalizasyonu, tekilleştirme, 10 hata sınırı) geçer.

Geçen testlerin ham çıktıları yutulur; yalnızca özet ve kırılan noktalar döndürülür.

**Standart JSON Çıktısı (`quench run --json` ve MCP `verify_changes` yanıtı):**

```json
{
  "status": "failed",
  "mode": "docker-warm",
  "project_dir": "/path/to/repo",
  "duration_ms": 840,
  "full_suite_triggered": false,
  "changed_files": ["internal/diff/git.go"],
  "summary": {
    "total_checks": 2,
    "passed": 1,
    "failed": 1,
    "skipped": 0
  },
  "checks": [
    {
      "name": "vet",
      "status": "passed",
      "duration_ms": 210
    },
    {
      "name": "test",
      "status": "failed",
      "duration_ms": 620,
      "truncated_count": 0,
      "failures": [
        {
          "file": "internal/diff/git_test.go",
          "line": 42,
          "column": 0,
          "symbol": "TestParsePorcelain",
          "message": "expected 3 files, got 2",
          "suggested_scope": "internal/diff",
          "raw_excerpt": "git_test.go:42: expected 3 files, got 2"
        }
      ]
    }
  ]
}
```

* **Hata Tekilleştirme & Kırpma Kısıtı:** Bir check içinde 10'dan fazla benzersiz hata varsa yalnızca ilk 10 hata `failures` dizisinde döner ve geri kalan sayı `"truncated_count": N` alanında bildirilir.

### 3.5. MCP Server (`quench mcp`)

Kodlama ajanlarının MCP yapılandırmasına tek komutla eklenir. Tüm tool'lar opsiyonel `project_dir` parametresi alır; verilmezse sunucunun başlatıldığı çalışma dizini (veya `--dir` bayrağı) kullanılır.

Expose edilen tool'lar:

1. **`verify_changes`**
   * Parametreler:
     * `project_dir` (`string`, opsiyonel): Hedef git deposunun yolu.
     * `base_ref` (`string`, opsiyonel): Karşılaştırılacak git referansı (örn. `main`, `HEAD~1`).
     * `checks` (`string[]`, opsiyonel): Yalnızca seçili check isimlerini çalıştır (örn. `["lint", "test"]`).
     * `mode` (`string`, opsiyonel): `"docker"` | `"local"` (varsayılan config'den gelir, Docker erişilemezse otomatik veya açık fallback bilgisi verir).
   * Çıktı: Yukarıdaki sıkıştırılmış JSON `RunReport`.
2. **`sandbox_status`**
   * Parametreler: `project_dir` (`string`, opsiyonel)
   * Çıktı: Warm container adı, durumu (`running` / `stopped` / `absent`), imaj, uptime, bağlı cache volume'ler, lockfile senkron durumu ve tespit edilen stack.
3. **`sandbox_reset`**
   * Parametreler: `project_dir` (`string`, opsiyonel), `purge_cache` (`boolean`, opsiyonel)
   * Çıktı: Warm container'ı (ve `purge_cache: true` ise named cache volume'lerini) sıfırlar.
4. **`explain_scope`**
   * Parametreler: `project_dir`, `base_ref`, `checks`, `config` (hepsi opsiyonel; `verify_changes` ile aynı config/diff yolu).
   * Çıktı: Hiçbir komut çalıştırmadan, check başına `{name, scope, scope_reason, command, matched_files_count, target_tests (en çok 20)}` ve `changed_files_count` / `deleted_files_count`.
5. **`get_last_report`**
   * Parametreler: `project_dir` (`string`, opsiyonel)
   * Çıktı: Bu sunucu sürecinin o dizin için ürettiği son `verify_changes` raporu (compact biçim, bellek içi); yoksa hata sonucu.

**Eşzamanlılık, iptal, ilerleme.** `tools/call` istekleri kendi goroutine'inde (en çok 4 eşzamanlı) çalışır; uzun bir `verify_changes` sırasında `ping`, `tools/list` ve diğer çağrılar yanıtlanır. `notifications/cancelled` (`params.requestId`) ilgili isteğin context'ini iptal eder: yanıt gönderilmez ve yerel (`local`) modda `cmd`/`sh` çocuk süreç ağacı öldürülür (Windows'ta `taskkill /T /F`, Unix'te süreç grubu SIGKILL; Docker modunda her check komutu `/tmp/quench-run-<token>.pid` dosyasına pid yazan ve (varsa) `setsid` ile kendi oturumunda çalışan bir sarmalayıcıyla başlar; iptal/zaman aşımında ayrı bir `docker exec` (5 sn sınırlı) yalnız o pid'in sürecini/grubunu TERM, 1 sn sonra KILL ile öldürür, ardından yerel `docker exec` istemcisi sonlanır; paylaşılan sıcak konteynerdeki diğer işlere dokunulmaz). İstek `params._meta.progressToken` taşıyorsa her check bitişinde (atlanan/önbellekten gelenler dahil) `notifications/progress` (`progress`, `total`, `message`) gönderilir; bildirimler hiçbir zaman son yanıttan sonra yazılmaz. stdin EOF'ta sürmekte olan istekler tamamlanıp yanıtlanır; sunucu context'i iptal edilirse hepsi iptal edilir.

---

## 4. CLI Komutları

* `quench init [--dir <path>] [--force]`: Projeyi tarar, tespit edilen stack ve imaj sürümüne göre hazır `quench.yaml` üretir.
* `quench run [--dir <path>] [--base <ref>] [--json] [--local] [--only lint,test] [--fail-fast]`: Diff-aware doğrulamayı çalıştırır.
  * Exit code: `0` (tüm kontroller geçti veya değişen ilgili dosya yok), `1` (en az bir kontrol başarısız), `2` (konfigürasyon/runtime hatası).
* `quench warm [up|status|down|gc] [--dir <path>] [--purge-cache]`: Sıcak Docker sandbox'ı manuel yönetir.
* `quench mcp [--dir <path>]`: `stdio` üzerinden JSON-RPC 2.0 MCP sunucusunu başlatır.

---

### `quench run --audit`

`--audit` first runs normal diff-scoped verification, then runs the full suite for
the same selected checks without reading or writing the memo cache. The full pass
does not filter diagnostics to changed lines or stop after a failure. `--only`
still limits which checks run. With `--fix`, fixes run only before the narrow pass.

The narrow report retains its status and exit code. JSON adds an `audit` object
with `full_duration_ms`, `full_status`, and `false_negatives`; each finding includes
the check, its narrow scope/reason, and fingerprints of missed failures. Text adds
an audit count and one line per finding. SARIF and GitHub output stay unchanged.
One history entry records the narrow run and its audit summary. MCP
`verify_changes` accepts the equivalent optional boolean `audit` (default `false`).

When a local audit finds candidate false negatives, it reruns the affected checks
from the explicitly requested base ref (`--base` or MCP `base_ref`), or `HEAD`
when none was specified. If every missed fingerprint also failed at the base,
the finding moves to `preexisting_failures`. A partial match leaves only new
fingerprints in `false_negatives`. The audit reports the baseline status, and
history and stats record the pre-existing finding count.
Use `--no-audit-baseline` or set MCP `audit_baseline` to `false` to disable the
baseline. MCP `audit_baseline` defaults to `true`. Docker audits report
`skipped: docker sandbox (use --local)` when there are candidates to verify.

### Check retries and flaky detection

`retries: N` on a check (0-3) and top-level `default_retries` (0-3) re-run a failing
**test** check (kind `test`, or no kind and a test parser: go-test, vitest, jest, pytest,
rust-test, nextest, node-test, bun-test, junit-xml) up to N more times with the same
command. Lint, typecheck and build checks are never retried; values above 3 are config
errors. `quench run --retries N` overrides config for eligible checks.

If a retry passes, the check is `passed` with `flaky: true`, `attempts` (total runs) and
`flaky_failures` (failures of the first attempt). If every attempt fails, it is `failed`
with `attempts = N+1` and the failures of the last attempt. Timeouts, execution errors and
cancellation are never retried. A run containing a flaky pass is not memoized. Text output
marks flaky passes `[PASS~]`, GitHub output emits `::warning`, SARIF is unchanged. History
records `flaky`/`attempts` per check; `quench stats` reports `flaky_checks` and `top_flaky`
(top 5 check names by flaky count). In `--audit`, a flaky narrow pass that fails in the
full run is a candidate false negative.

## 5. Faz Bazlı Geliştirme Planı

1. **Faz 1 — İskelet, Config & Diff Motoru**
   * `go.mod` kurulumu, Cobra CLI iskeleti.
   * `internal/config` (YAML loader + Go/Node/Python auto-detect + dinamik sürüm çıkarımı).
   * `internal/diff` (`git` wrapper + path/package/test resolver + kritik dosya tetikleyicisi).
   * *Kabul Kriteri:* Geçici git repolarında unit testlerle değişen dosya, paket, Python test eşlemesi ve kritik dosya fallback tespiti %100 geçmeli.
2. **Faz 2 — Local Runner & Parser Katmanı**
   * `internal/sandbox/local.go` ve `internal/runner` (paralel orkestrasyon + context timeout + şablon değişken ikamesi).
   * `internal/parser`: Go (`go test -json`, `go vet`, `golangci-lint`), Node (`tsc`, `eslint`, `vitest`/`jest`), Python (`ruff`, `mypy`/`pyright`, `pytest`) ve `generic` parser'ları + 10 hata sınırı.
   * `quench run --local --json` uçtan uca çalışır hale gelir.
   * *Kabul Kriteri:* `testdata/` içindeki bilerek hatalı mini repolarda (Go, TS, Python) sıkıştırılmış doğru JSON üretilmeli.
3. **Faz 3 — Warm Docker Sandbox & Lockfile Sync**
   * `internal/sandbox/docker.go`: Container lifecycle (`EnsureWarm`, `Exec`, `Status`, `Reset`, `Teardown`, `GC`), named cache volume bağlama, lockfile hash senkronizasyonu, `quench warm` alt komutları.
   * Docker daemon erişilemiyorsa net hata mesajı veya fallback desteği.
   * *Kabul Kriteri:* İlk çalışmada container ayağa kalkmalı, ikinci `quench run` çağrısında container yeniden oluşturulmadan `<2s` içinde yanıt dönmeli.
4. **Faz 4 — MCP Server Entegrasyonu**
   * `internal/mcp/server.go` ve `quench mcp` komutu (`project_dir` destekli `verify_changes`, `sandbox_status`, `sandbox_reset`).
   * *Kabul Kriteri:* JSON-RPC `stdio` istemcisi üzerinden uçtan uca `initialize` → `tools/list` → `tools/call (verify_changes)` testi hatayı yakalayıp doğrulamalı.
5. **Faz 5 — Paketleme, Benchmark & Lansman Hazırlığı**
   * `.goreleaser.yaml` (Linux/macOS/Windows tek binary build) ve GitHub Actions CI + Release workflow'ları.
   * `README.md`: Mimari özet, demo akışı, Claude Code / Codex / Cursor / OpenCode MCP kurulum snippet'leri, "Classic CI vs `quench` Warm Sandbox" benchmark tablosu.

### Node workspaces

Node checks discover packages from root `package.json` workspaces (array or
`packages` object) and `pnpm-workspace.yaml`. Patterns support path segment globs
(`*`, `?`, and character classes), `**` for any number of segments, one
non-nested brace expansion such as `{apps,packages}`, and `!` exclusions.
Workspace packages require a `package.json`. The root joins the workspace graph
when its manifest declares a name or dependencies. Recursive discovery skips dot
directories and `node_modules`.

Checks accept optional `kind: test | lint | typecheck | build`. Detected checks set
this field. For existing configurations without `kind`, names containing `test`
retain test import expansion. Relative tsconfig `extends` chains and arrays are
followed to depth five, with child compiler options overriding inherited values.

A workspace dependency change reaches its transitive dependents. Test checks with
`changed_files` or `mapped_tests` scope can select test files through package
imports, path aliases, and local reverse imports. They run the full suite when
they find no test targets or a dependency reaches a test setup or config file.
Related-tests commands run the full suite for workspace
dependency changes. `kind: lint` runs the full suite for workspace dependency
changes by default. Set `skip_on_dependency_change: true` on a lint check to skip
dependency-only changes. Build, typecheck, and other project/package scope checks
run fully. Root package manifests, lockfiles,
`pnpm-workspace.yaml`, and root Node tool configuration force full runs.

### Local environment prefixes and audit environment failures

Local commands accept leading `NAME=value` assignments, including quoted values.
They override the check's `env` map and apply to the entire shell invocation. Only
assignments at the beginning of the whole command are extracted; assignments after
operators such as `&&` are left to the shell. Docker commands remain shell-native.

Failed checks matching the supported missing-tool or dependency signatures are marked
`environmental` and shown as `[ENV]` with a hint. They still fail the run. Audit
collects environmental full-run failures in sorted `env_failures` instead of counting
them as false negatives; history and stats record their count. Audit findings always
include `narrow_reason`, including when a check was absent from the narrow run.
