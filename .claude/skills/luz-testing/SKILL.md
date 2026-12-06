---
name: luz-testing
description: Automated testing standards for Luz Writer - Go table-driven tests with the race detector, golden files for TeX/EPUB/preamble output, fakes for TeX binaries and Wails runtime, Vitest for Pinia stores and TS logic. Use when writing or reviewing tests for any card.
---

# SKILL: Automated Testing

Every card ships tests covering **positive, negative and edge** scenarios for its own scope.

## Go
- Table-driven tests, `t.Parallel()` where safe; package `x_test` for public API tests.
- `go test -race` is mandatory; concurrency code (locks, worker pool, EventHub, index) needs a test that
  exercises it with goroutines (e.g. 50 concurrent readers + writers).
- Filesystem: use `t.TempDir()`; never write outside it. Projects under test are built from `testdata/` fixtures.
- **Golden files** for deterministic text output (`.tex`, preamble, `nav.xhtml`, `content.opf`):
  `testdata/<case>.golden`, regenerated only with `-update` flag and reviewed in the PR.
- **Determinism tests**: shuffle inputs (map order, user click order, plugin registration order) and assert byte-identical output.
- External processes (`lualatex`, `xelatex`, `pdflatex`) go behind a `CommandRunner` interface; unit tests use fakes.
  Real-engine integration tests use build tag `//go:build integration` and `t.Skip` when the binary is absent.
- Wails runtime (`runtime.EventsEmit`) behind an `Emitter` interface; tests assert published topics/payloads.
- Security tests are mandatory where relevant: path traversal (`../`, absolute paths, symlinks), TeX injection via text,
  zip-slip in `.luzplugin`, bad signatures, permission-denied paths.
- `pluginData` round-trip test (unknown namespaces preserved) for every persisted struct.

## Frontend (Vue 3 + TS)
- Vitest + @vue/test-utils; Pinia stores tested with `createPinia()` per test.
- Pure logic (layout tree ops, schema mapping, event echo filtering) lives in plain TS modules with unit tests.
- Wails bindings are mocked via the typed client in `frontend/src/bridge`; never call `window.go` directly in tests.
- `npm run type-check` must pass with `strict: true` and no `any` (use `unknown` + narrowing).

## Naming
`TestSolver_Stage4_TiesBrokenByWeightThenID`, `it('splits a tab group horizontally and keeps sizes summing to 100')`.
