---
name: luz-git-ci
description: Git workflow and CI gates for Luz Writer - branch naming, Conventional Commits, PR rules, ADR rule and the mandatory checks (go vet, go test -race, vue-tsc type-check, Vitest, wails build). Use before committing, pushing, opening a PR or declaring a card done.
---

# SKILL: Git Workflow & CI Gates

## Branches & commits
- `main` is protected by review; one branch per card: `card/LW-NNN-<kebab-slug>`.
- Conventional Commits, English, imperative: `feat(solver): add Kahn topological ordering [LW-032]`.
  Types: feat, fix, refactor, test, docs, build, ci, chore. Scope = module (workspace, ast, texgen, solver, engines,
  preflight, exporter, epub, plugins, sandbox, search, events, bridge, ui, editor, scaffold).
- Small, reviewable commits; no generated noise (except `frontend/wailsjs/**` when bindings change and `go.sum`/`package-lock.json`).
- Never commit: `node_modules/`, `build/bin/`, `frontend/dist/`, user projects, `.luz-workspace.json`, secrets, license tokens, signing keys.

## Mandatory gates (local, then CI)
| Gate | Command |
|---|---|
| Go format | `make fmt-check` (every Go file of the repository, without `node_modules`) |
| Go static | `go vet ./...` |
| Go tests | `go test -race ./...` (race detector is mandatory for every Go package) |
| FE types | `cd frontend && npm run type-check && npm run type-check:node` (`vue-tsc --noEmit` for the app, `tsc -p tsconfig.node.json` for `vite.config.ts` and `vitest.config.ts`; strict, no `any`) |
| FE tests | `cd frontend && npm run test -- --run` |
| FE lint | `cd frontend && npm run lint` |
| Build | `wails build -clean` (CI on Linux; requires webkit2gtk dev libs) |

A card is done only when its gates pass AND its Trello checklist is fully ticked.

## Pull requests
- Title `[MODULE] LW-NNN <card title>`; body: summary, verification output (compressed), derived decisions, containment reports.
- One card per PR. Do not merge your own PR. Never force-push `main`.
- Merge authority: the `scad-reviewer` agent (`.claude/agents/scad-reviewer.md`) squash-merges a card PR only after
  posting `Verdict: APPROVE`; governance, ADR acceptance and contract changes are escalated to the architect.

## ADR rule
Any new Go module, npm package, framework, binary or protocol not already accepted requires
`docs/adr/NNNN-<slug>.md` (Context, Decision, Alternatives, Consequences) approved before use.
