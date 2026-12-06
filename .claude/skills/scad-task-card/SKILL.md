---
name: scad-task-card
description: SCAD template and rules for authoring self-contained atomic task cards on the Luz Writer Trello board (title prefix, contracts, isolation boundary, Blocked by/Blocks, acceptance checklist, labels, list flow). Use when creating, splitting or rewriting any card, including bug cards from QA.
---

# SKILL: Authoring Atomic Task Cards (Trello board "Luz Writer")

## Board flow (lists)
`📥 Backlog` -> `✅ Ready` (all blockers Done) -> `🚧 In Progress` -> `🔎 Review` -> `🧪 QA` -> `🏁 Done`;
side lists: `⛔ Blocked`, `📘 Guide, Decisions & Gaps` (board guide, label legend, open gaps).

## Title
`[MODULE] LW-NNN <Imperative verb + atomic deliverable>`
MODULE ∈ SCAFFOLD, CORE-WS, AST, SOLVER, PREFLIGHT, EXPORTER, PLUGINS, IPC, UI. IDs are never reused.

## Labels
Exactly one colour label per card, by module group (labels are unnamed; legend lives in the board guide card):
green = SCAFFOLD / CORE-WS / IPC, yellow = AST, orange = SOLVER / PREFLIGHT, red = EXPORTER, purple = PLUGINS, blue = UI.
Stack, Extension Point, Security, ADR and QA-Bug go in the description header (`**Type:**`, `**Stack:**`, Notes), not as labels.

## Description template (English, Markdown)
```markdown
**Type:** Feature | Adapter | Infra | QA-Bugfix   **State:** PRE-PROD
**Spec:** specs/0X-<FILE>.md §<sections>
**Contracts:** luz-context/references/<file>.min.md [§...]; decisions D-xx
**Blocked by:** LW-AAA, LW-BBB (or NONE)   **Blocks:** LW-CCC (or NONE)

### Goal
1-2 sentences.

### Isolation boundary
- CREATE path/to/file.go
- CREATE path/to/file_test.go
- MODIFY path/to/other.go (what part only)

### Embedded contract
Exact signatures / JSON / rules needed so the agent does not need to explore.

### Notes
Edge cases, derived decisions, open gaps (G-xx) that must stop the agent.
```

## Checklist "Acceptance Criteria"
Objective and verifiable items only, e.g. "go test -race ./internal/compiler/solver/... passes",
"golden file testdata/x.golden matches", "npm run type-check passes", "path traversal input returns ERR_PATH_TRAVERSAL".
Typically 3 items: functional, negative/security, and the gate (`go vet` + `go test -race ./<pkg>/...`, or `npm run type-check` + Vitest).
"git diff --name-only main... ⊆ Isolation boundary" is part of the board-wide Definition of Done (guide card) and applies to every card.
Never put HTML entities or angle-bracket placeholders in checklist items (Trello stores them literally).

## Atomicity rules
- One package (Go) or one component/store (Vue) per card when possible; never two cards editing the same file in parallel.
- A card must be finishable in one agent session (~≤ 600 lines incl. tests).
- Shared files (e.g. `main.go` wiring) get their own small wiring card.

## QA bug cards (Phase IV)
Same template + footer: Originating QA layer, Steps to reproduce, Expected (per spec), Observed (log/screenshot), Related files.
QA agents only diagnose and create cards; they never fix code.
