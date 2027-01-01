# ADR-0001: Third-party dependency register for Core v1

- **Status:** Accepted (architect, PR #4 review, 2026-12-06)
- **Date:** 2026-12-06
- **Card:** LW-003
- **Deciders:** architect (accepts via PR review)
- **Supersedes:** none
- **Amended:** 2026-12-18, LW-243: adds #8 `golang.org/x/text` (approved by the project owner)
- **Amended:** 2027-01-01, LW-067: adds #9 `dlclark/regexp2/v2`, and the limits of goja to #5 (approved by the
  project owner by merging the PR of LW-067)
- **Amended:** 2027-01-01, LW-353: #5, a process for each plugin (chosen by the project owner)
- **Unblocks:** LW-005, LW-006, LW-051, LW-062, LW-064, LW-065, LW-067, LW-076

## Context

The Luz Writer stack is closed: specs/00 §2 forbids any library outside the declared stack
without an ADR. Derived decision D-09 lists the third-party pieces Core v1 still needs:
ULID generation, a WebSocket server for companion windows, a license token format, an exact
PDF page count "in pure Go", and the spec-named goja plugin runtime. The frontend also needs
its spec-named libraries pinned: Pinia, Reka UI and TipTap v2. Plugin manifests carry a
semver `version`, so semver parsing is needed too.

Constraints applied to every choice:

- **License** must be compatible with Apache-2.0 (the project license). MIT, BSD, ISC and
  Apache-2.0 are accepted. Copyleft (GPL, LGPL, AGPL, MPL) is rejected for linked code.
- **Pure Go, no cgo** for every Go module, so `wails build` stays a single static toolchain
  build on Linux, Windows and macOS.
- **Offline-first:** no dependency may make network calls on its own.
- **Few dependencies:** prefer the standard library and `golang.org/x/*`. Prefer modules
  with zero or few transitive dependencies.
- **Maintenance:** a release or commit within the last 12 months, or a feature-complete
  library with a frozen, small API.
- **Go language version (gap G-01):** `go.mod` declares `go 1.23` and the toolchain is
  Go 1.26.0. Several current releases below require a newer `go` directive (see the
  "Go directive" column). This ADR therefore depends on a G-01 decision; see
  [Prerequisite: Go language floor](#prerequisite-go-language-floor-g-01).

Facts below were checked on 2026-12-06 with `go list -m -versions`, the Go module proxy,
the module source (LICENSE files, `go.mod`, `import "C"` search) and `npm view`.

## Decision

### Register

| # | Need | Choice | Pinned version | License | Go directive | cgo |
|---|---|---|---|---|---|---|
| 1 | ULID | `github.com/oklog/ulid/v2` | `v2.1.2` | Apache-2.0 | 1.15 | none |
| 2 | Companion WebSocket | `github.com/coder/websocket` | `v1.8.17` | ISC | 1.26 | none |
| 3 | License token | PASETO `v4.public` via `aidanwoods.dev/go-paseto` | `v1.6.0` | MIT | 1.24.0 | none |
| 4 | PDF page count | Own minimal parser in `internal/exporter/pdf`, standard library only | n/a | Apache-2.0 (ours) | n/a | none |
| 5 | Plugin JS runtime | `github.com/dop251/goja` | `v0.0.0-20261203221755-2444fb574d84` | MIT | 1.26.0 | none |
| 6a | FE state | `pinia` | `4.1.0` | MIT | n/a | n/a |
| 6b | FE primitives | `reka-ui` | `2.12.0` | MIT | n/a | n/a |
| 6c | FE editor | `@tiptap/vue-3`, `@tiptap/core`, `@tiptap/pm`, `@tiptap/starter-kit` | `2.27.3` (all) | MIT | n/a | n/a |
| 7 | Semver | `golang.org/x/mod/semver` (module `golang.org/x/mod`) | `v0.43.0` | BSD-3-Clause | 1.26.0 | none |
| 8 | Unicode normalisation and case folding | `golang.org/x/text/unicode/norm`, `golang.org/x/text/cases` (module `golang.org/x/text`) | `v0.45.0` | BSD-3-Clause | 1.26.0 | none in the packages used (`cases/icu.go` needs the `icu` build tag, never set) |
| 9 | Time limit for the regular expressions of goja | `github.com/dlclark/regexp2/v2` | `v2.11.0` | MIT | 1.25 | none |

Already in the stack and **not** new dependencies: Plugin package signatures use
`crypto/ed25519` and `crypto/sha256` from the standard library (specs/05 §2). Wails `v2.17.6`
and Vue `^3.5` are already accepted.

Usage rules that apply to all entries:

- Go modules are added by the first card that imports them, with the exact version above,
  and `go.sum` is committed in that card.
- npm packages are added with exact versions (`npm install --save-exact`), no caret or tilde
  ranges, and `package-lock.json` is committed in that card.
- Each library is wrapped behind a package of ours (listed per decision below). Other
  packages import our wrapper, never the library, so a later swap touches one package.

### Prerequisite: Go language floor (G-01)

Current goja and `golang.org/x/mod` releases declare `go 1.26.0`, and go-paseto `v1.6.0`
declares `go 1.24.0`. Adding them raises the module's effective `go` directive past 1.23.

**Accepted choice (G-01 resolved):** `go 1.26`. Raise `go.mod` to `go 1.26` (matching `.tool-versions` golang 1.26.0)
in the first card that adds one of these modules, and close G-01 with that. Wails `v2.11.0`
declares `go 1.22.0`, so it is not affected.

**Not adopted.** These `go 1.23`-compatible fallback pins were considered and rejected
when G-01 was resolved as `go 1.26`. They are kept for the record only; the primary pins
in the register apply:

| Module | go 1.23-compatible pin | Cost |
|---|---|---|
| `aidanwoods.dev/go-paseto` | `v1.5.4` (go 1.18) | Older `x/crypto` floor, otherwise equal |
| `golang.org/x/mod` | `v0.27.0` (go 1.23.0) | None for `semver` |
| `github.com/dop251/goja` | `v0.0.0-20260603125802-cfe4039cb6d7` (last commit with the go 1.20 directive; the next commit, `ee53f31eb161`, raised it to 1.25) | About 6 months of ECMAScript, regexp and Unicode fixes lost (June to December 2026), and every later goja upgrade blocked. **Not recommended.** |

### 1. ULID: `github.com/oklog/ulid/v2` v2.1.2

- Used only in `internal/platform/ids` (D-04). Output: 26-character uppercase Crockford
  base32, as the conventions require.
- **Monotonic entropy:** the generator uses `ulid.Monotonic(crypto/rand.Reader, 0)` held
  in an `ids.Generator` struct with its own `sync.Mutex`. It is created once at start-up
  and injected. We do not use the package-level `ulid.Make()`, because the conventions
  forbid global mutable state and tests need an injectable clock and entropy.
- No runtime dependencies. `github.com/pborman/getopt` appears in its `go.mod` for the
  bundled CLI only, and is not compiled into our binary.

### 2. Companion WebSocket: `github.com/coder/websocket` v1.8.17

- **Amended 2026-12-28:** pinned at v1.8.17 instead of v1.8.15, before any code used it.
  Versions before v1.8.16 have GHSA-33vc-2298-wqj8 (high): a crafted handshake header makes
  the server allocate about 100 times its size. The license and the absence of dependencies
  did not change.
- Used only in `internal/workspace/companion` (127.0.0.1 HTTP+WS server, specs/01).
- Uses `context.Context` first on every blocking call, which matches the CONCURRENCY
  convention and makes cancellation on window close simple. Uses `net/http` handlers, so
  the `X-Luz-Session-Token` check is ordinary middleware. Has zero dependencies, is
  maintained by Coder, and v1.8.17 was released in 2026-12.
- `wsjson` helpers may be used for message framing. Compression stays disabled
  (loopback traffic only).

### 3. License token: PASETO v4.public via `aidanwoods.dev/go-paseto` v1.6.0

- Used only in `internal/plugins` (EntitlementManager, specs/05 §2.3).
- `v4.public` = Ed25519 signatures with a fixed, versioned algorithm. Tokens carry no
  algorithm header, so the JWT `alg` confusion attacks (`none`, HS/RS swap) cannot happen.
  Claims: `sub` = plugin id, `exp`, `iat`, plus custom claims for `sku` and the
  last-online-validation time that `offlineGraceDays` uses.
- The verifier accepts **only** `v4.public` with the pinned publisher public key. Local
  (`v4.local`) and v1 to v3 parsers are never called.
- Transitive deps: `aidanwoods.dev/go-result` v0.3.1 (MIT) and `golang.org/x/crypto`
  (BSD-3-Clause). There is no cgo.

**Open trade-off (architect decides): PASETO vs standard-library Ed25519-signed JSON.**

| | PASETO v4.public (recommended) | stdlib Ed25519 + JSON |
|---|---|---|
| New modules | 2 (+ `x/crypto`) | 0 |
| Format | Published spec, test vectors, libraries in most server languages | Ours. We must define canonical bytes, encoding, expiry and versioning ourselves |
| Marketplace server (G-06, unspecified) | Can use any PASETO library | Must re-implement our format exactly |
| Misuse risk | Low: versioned, one algorithm per version | Low if done right, but the canonicalization and replay rules are ours to get right and to test |

Why the recommendation: the license token is shared with a server we do not control yet
(G-06). A standard format with published test vectors is the safer interop contract, and
two small MIT modules are a small price. **Swap condition:** if the architect prefers zero
dependencies, use stdlib Ed25519 over a canonical JSON payload (`{"v":1,...}`, sorted keys,
base64url, `payload.signature`). Its implementation card must then ship golden test vectors.

**Accepted choice:** PASETO v4.public via `aidanwoods.dev/go-paseto` v1.6.0. The stdlib
Ed25519-signed JSON option is not adopted.

### 4. PDF page count: own minimal parser, standard library only

- Lives in `internal/exporter/pdf`, function `PageCount(r io.ReaderAt, size int64) (int, error)`.
  It fills `BuildCompletedEvent.pageCount` (specs/04, "parse PDF in pure Go => exact
  pageCount"). D-09 already prefers our own parser.
- **Scope the implementing card must cover.** "Minimal" cannot mean "classic xref only".
  pdfTeX and LuaTeX (TeX Live defaults, PDF 1.5+) and xdvipdfmx write compressed
  cross-reference **streams** and put the `/Pages` object inside **object streams**. So the
  parser must:
  1. Find the last `startxref` in the file tail.
  2. Parse a classic `xref` table **or** an xref stream (`/Type /XRef`, `/W`, `/Index`,
     `/Prev` chain, FlateDecode with PNG `Up` predictor via `compress/zlib`).
  3. Resolve `/Root` -> `/Pages` and read its `/Count`. Resolve objects inside
     `/Type /ObjStm` streams when needed.
  4. Reject encrypted files and anything unexpected with an error, never a panic.
- Inputs are only PDFs produced by our own TeX build (I-04), so the supported feature set
  is closed and testable with golden PDFs from each engine (lualatex, xelatex, pdflatex)
  in `testdata/`.
- Estimated size: about 300 to 500 lines plus tests, with no dependencies.

**Open trade-off (architect decides): own parser vs `github.com/pdfcpu/pdfcpu` v0.16.4.**
pdfcpu (Apache-2.0, pure Go, active, released 2026-10) is the fallback if the parser card
grows past its estimate or hits an engine output it cannot read. It is not the default
because it is large: it adds `go.yaml.in/yaml/v3`, `golang.org/x/image`, `golang.org/x/text`,
`golang.org/x/crypto`, `hhrutter/tiff` and `google/jsonschema-go` to the module graph
(`spf13/cobra` too, though it is only imported by pdfcpu's `cmd/` and would not be linked),
to read one integer. It also declares `go 1.26.0` (see G-01).

**Accepted choice:** own PDF page-count parser (standard library only). pdfcpu is not
adopted and stays a fallback that needs an ADR amendment.

### 5. Plugin JS runtime: `github.com/dop251/goja` (spec-named)

- Pinned to pseudo-version `v0.0.0-20261203221755-2444fb574d84` (commit `2444fb574d84`,
  2026-12-03). goja publishes no tags, so we pin a commit and upgrade it on purpose, in its
  own PR that runs the sandbox test suite.
- Used only in `internal/plugins/sandbox`. One VM per plugin. `goja_nodejs` modules
  (`require`, `console`, `process`) are **not** registered (specs/05: no os, fs, net,
  process, require). Only the injected `luz` object is exposed.
- Transitive deps (all permissive, none cgo): `dlclark/regexp2/v2` (MIT),
  `go-sourcemap/sourcemap` (BSD-2-Clause), `goccy/go-yaml` (MIT), `google/pprof`
  (Apache-2.0), `Masterminds/semver/v3` (MIT), `dop251/goja_nodejs` (MIT, compiled only if
  imported), `golang.org/x/text` (BSD-3-Clause).
- **Source maps are off** (`parser.WithDisableSourceMaps`): by default goja opens the file that a
  `sourceMappingURL` comment of the script names.
- **Each plugin has a process of its own** (chosen by the project owner on 2027-01-01, LW-353). goja has
  no memory limit, and Go cannot recover when memory runs out: one line such as `"a".repeat(2**33)`, or a
  very deep `JSON.parse`, ends the process that it runs in. Checked with the pinned version. So the
  script runs in this executable started again (`__luz-plugin`), as TeX does, and the app stays up.
  - Endless loops and recursion and slow regular expressions only end the call. A script that keeps too
    much memory or does not stop, or a crash, ends the process.
  - The process limits its own memory: `RLIMIT_DATA` on Linux, a Job Object on Windows. macOS has no such
    limit (ADR-0002 §5). The process also measures its memory every 10 ms during a call, on every system,
    and ends when it has too much (LW-354).
  - The app refuses a result with more than 200,000 values: a small JSON text can take much more memory
    once decoded.
  - The process has the rights of the user. What keeps the script from files and the network is goja,
    not the system.

### 6. Frontend: Pinia, Reka UI, TipTap v2

| Package | Exact version | License | Peer notes |
|---|---|---|---|
| `pinia` | `4.1.0` | MIT | peers `vue ^3.5.11`, `typescript >=5.6.0`, `@vue/devtools-api ^8.2.1` (8.2.1, MIT; npm installs it as a peer) |
| `reka-ui` | `2.12.0` | MIT | peer `vue >=3.5.22` |
| `@tiptap/vue-3` | `2.27.3` | MIT | peers `@tiptap/core`, `@tiptap/pm` `^2.7.0` |
| `@tiptap/core` | `2.27.3` | MIT | |
| `@tiptap/pm` | `2.27.3` | MIT | bundles the ProseMirror packages (MIT) |
| `@tiptap/starter-kit` | `2.27.3` | MIT | brings the matching `@tiptap/extension-*` packages |
| `@tiptap/extension-code` | `2.27.3` | MIT | the `code` mark, extended by our schema (same-family rule below) |
| `@tiptap/extension-table` | `2.27.3` | MIT | the `table` node, its commands and keys (same-family rule below); uses `prosemirror-tables` (MIT), which `@tiptap/pm` already brings |

- **TipTap v2 is spec-named** (STACK: TipTapV2). npm `latest` is now `3.35.1`. The v2 line
  is published under the `v2-latest` dist-tag and still gets patch releases (2.27.3 came
  out on 2026-09-04). We pin v2 as the spec says. Moving to v3 would change the spec and
  needs its own ADR.
  **Accepted choice:** TipTap v2, pinned at `2.27.3`.
- **Same-family rule:** official `@tiptap/extension-*` packages (MIT, same publisher) may be
  added by editor cards at **exactly** the pinned TipTap version without a new ADR. They
  must be added to this register's table in the same PR. Pro or paid TipTap extensions are
  never allowed.
- Reka UI provides headless primitives only. Our components live in
  `frontend/src/components`. FORBIDDEN_UI_LIBS (shadcn-vue, vuetify, quasar, flowbite)
  stay forbidden, including as wrappers around Reka UI.
- Pinia stores use setup syntax (FE_STYLE).

### 7. Semver: `golang.org/x/mod/semver` v0.43.0

- Used in `internal/plugins` for the manifest `version` and for upgrade comparisons.
- The package needs a leading `v`. Our wrapper `plugins.ParseVersion` adds it, rejects
  inputs that already carry one, and requires the full `MAJOR.MINOR.PATCH` form
  (`semver.IsValid` plus a canonical check), so `1.2` is rejected.
- It has no range or constraint matching. Core v1 has no constraint field in `plugin.json`
  (specs/05), so none is needed. If a later spec adds one (for example
  `engines.luzWriter: ">=1.2"`), `github.com/Masterminds/semver/v3` (MIT) is the planned
  swap. It is already in the module graph as a goja dependency, so it would add no new
  module.

### 8. Unicode text: `golang.org/x/text` v0.45.0 (amendment, LW-243)

- Used through `internal/platform/textfold`. `CaselessKey` serves `internal/exporter/epub`
  for OCF 3.2 file-name uniqueness: names in an EPUB must
  be unique after Unicode canonical normalisation and case folding. The key is
  `NFC(Fold(NFD(name)))`, the Unicode canonical caseless match, so `é` precomposed and
  `e`+U+0301 clash, and so do `ß` and `SS`.
- Only `unicode/norm` and `cases` are imported. Both are pure Go and make no network calls;
  the module's network code is limited to its code generators (`internal/gen` and the
  `//go:build ignore` `maketables.go` files) and the `cmd/gotext` examples, none of which
  these packages import. The facts in this entry were checked on 2026-12-18 against the
  module cache.
- The module was already in the graph as an indirect dependency (through Wails, at
  `v0.22.0`); this entry makes it direct and pins it.
- `Decompose` (NFKD) serves `workspace.Slugify`, which folds titles to ASCII (LW-122).
- Wrapper: `internal/platform/textfold` is the only package that imports x/text; other
  packages use it instead.

### 9. Regular expressions of goja: `github.com/dlclark/regexp2/v2` v2.11.0 (amendment, LW-067)

- goja runs the regular expressions of a script with it, so it is in the module graph already, and this
  adds no module.
- `internal/plugins/sandbox` imports it only to set `DefaultMatchTimeout`. Without it a backtracking
  pattern such as `/^(a+)+$/` runs for hours, and an interrupt of goja does not stop it. goja has no
  option of its own for this.
- Its version is the one that goja asks for, and moves together with goja.

## Alternatives considered

| Need | Alternative | Why rejected |
|---|---|---|
| ULID | `github.com/google/uuid` (already indirect via Wails) with UUIDv7 | Spec requires ULID (26 chars, Crockford); a UUID string is a different format |
| ULID | Own ULID implementation | About 150 lines plus monotonic-overflow edge cases. oklog/ulid is the reference implementation, Apache-2.0, with no runtime deps |
| WebSocket | `github.com/gorilla/websocket` v1.5.3 (already indirect via Wails/echo) | No new module, but no context-aware API, and no release since 2024-06. The project was archived once (2022). It would also become a direct dependency on a Wails-internal transitive pin |
| WebSocket | `golang.org/x/net/websocket` | The package itself recommends other libraries. It lacks close handshake and ping/pong features |
| License token | `github.com/golang-jwt/jwt/v5` v5.4.0 (MIT) | Workable with EdDSA only, but the JWT `alg` header lets mistakes through. PASETO removes that class of bug for the same cost |
| License token | stdlib Ed25519 + JSON | Viable, zero dependencies. Not chosen because of the interop risk with the unspecified marketplace (see trade-off in decision 3) |
| PDF page count | `github.com/pdfcpu/pdfcpu` v0.16.4 | Fallback only: heavy transitive graph for one integer (see decision 4) |
| PDF page count | Parse `Output written on ... (N pages` from the TeX log | No PDF parsing, but the log line wraps at `max_print_line` and is engine text, not the artifact. Spec requires parsing the PDF. Kept as a possible test cross-check only |
| PDF page count | Shelling out to `pdfinfo` / `qpdf` | External binary, not pure Go, and not always installed |
| JS runtime | `github.com/robertkrimen/otto` | ES5 only, slow, little maintenance. goja is spec-named anyway |
| JS runtime | V8 (`rogchap.com/v8go`), QuickJS via cgo | cgo, which breaks the pure-Go rule |
| FE editor | TipTap v3 (`3.35.1`) | Not what the spec names. Needs a spec change and its own ADR |
| FE UI | shadcn-vue, Vuetify, Quasar, Flowbite | Forbidden by FORBIDDEN_UI_LIBS |
| Semver | `github.com/Masterminds/semver/v3` v3.5.0 | Lenient parsing (accepts `1.2`, `v1`) unless strict mode is used. Constraint support is not needed in v1. Kept as the planned swap |
| Semver | `github.com/blang/semver/v4` | No release since 2020 |
| Unicode folding | `strings.ToLower` / `strings.EqualFold` only | No normalisation: NFC-equivalent names would both be accepted in one EPUB, which OCF forbids; simple folding also misses `ß`/`SS` |
| Unicode folding | Own NFC tables | Thousands of lines of generated Unicode data to keep in step with Unicode releases; x/text is the Go project's own implementation |

## Consequences

- **Positive:** implementation cards LW-005, LW-006, LW-051, LW-062, LW-064, LW-065, LW-067
  and LW-076 can add exactly these modules and packages without ad hoc choices. Every Go
  addition is pure Go with a permissive license, so `wails build` and the race-detector
  gates are unaffected.
- **New direct Go modules (6):** oklog/ulid, coder/websocket, go-paseto, goja,
  `golang.org/x/mod` and `golang.org/x/text` (both from the Go project; #8 was added by
  amendment). New transitive modules are mostly through goja and go-paseto; all are MIT,
  BSD or Apache-2.0.
- **New direct npm packages:** pinia, reka-ui and 4 `@tiptap/*` packages.
- **G-01 is resolved as `go 1.26`.** The first card that adds goja, `x/mod` or go-paseto
  raises `go.mod` to `go 1.26` in the same PR.
- **PDF parser card** must budget for xref streams and object streams (decision 4). If that
  proves too costly, the architect may switch to pdfcpu by amending this ADR.
- **Upgrade duty:** goja is pinned to a commit and moves only in a dedicated PR. TipTap v2
  is in maintenance mode upstream, so a v2-to-v3 migration ADR will be needed eventually.
- **Licensing:** a third-party notices file (NOTICE / licenses listing for the shipped
  binary and frontend bundle) is needed before the first release. This is out of scope for
  this ADR and is suggested as a follow-up card.
- **Revisit when:** the marketplace protocol (G-06) is specified (re-check decision 3),
  plugin manifests gain version constraints (decision 7), or a pinned library stops
  getting releases for 12 months.
