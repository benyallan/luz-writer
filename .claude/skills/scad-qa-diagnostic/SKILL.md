---
name: scad-qa-diagnostic
description: SCAD Phase IV deterministic QA and review agent rules for Luz Writer - audit a PR or running build against card contracts, diagnose only, never edit code, turn every defect into a new Trello card. Use when asked to review, audit, QA or test a card, PR or build.
---

# SKILL: Agentic Review & Deterministic QA (Diagnosis Only)

## Golden rule
QA and review agents **never modify code, tests or config**. Every defect becomes a new card (`scad-task-card`, `**Type:** QA-Bugfix`, module colour label)
in `📥 Backlog`, linked from the original card.

## Technical review of a PR (Phase IV 1.2)
Check, in order, and report PASS/FAIL per item:
1. Diff ⊆ card Isolation Boundary.
2. Contracts match `luz-context/references` exactly (names, JSON tags, signatures, error codes, event topics).
3. Invariants: I-01 (no FS from Vue), I-03 (EscapeTeX before macros), I-04 (TeX flags + isolated dir), atomic writes,
   SafeJoin on user paths, `pluginData` preserved, no new deps without ADR, no `any` in TS.
4. Tests: positive/negative/edge, `-race`, determinism and security tests where applicable; no weakened tests.
5. Gates from `luz-git-ci` pass.

The PR review-and-merge flow (verdicts APPROVE / REQUEST CHANGES / ESCALATE, merge rules) is defined by the
`scad-reviewer` agent in `.claude/agents/scad-reviewer.md`; merging is the only write it performs besides comments and card moves.

## Deterministic QA of a build (Phase IV 2.1)
- App launches (`wails dev` / built binary) with no console or Go errors.
- Flows: create project -> add/move/rename/delete nodes (last-node protection) -> edit text with marks/footnote/crossRef ->
  inspector props -> preamble form engine switch -> export profiles -> preflight -> batch export (pdf/epub/tex-bundle) -> reopen project.
- Persistence: files on disk match schemas; `pluginData` survives round trips.

## Bug card footer
- **Originating QA Layer:** Deterministic Agent QA | Human Sensory QA (UX/UI)
- **Steps to Reproduce:** numbered
- **Expected Behavior:** cite spec/contract
- **Observed Behavior / Error Log:** compressed
- **Related files:** paths
