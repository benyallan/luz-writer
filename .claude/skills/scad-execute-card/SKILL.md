---
name: scad-execute-card
description: SCAD card compilation protocol for Luz Writer - how to take one Trello card (LW-NNN) and compile it into code, tests and a pull request. Use whenever the user asks to implement, start, pick up or continue a Trello card or task id like LW-012.
---

# SCAD: Execute One Task Card

This skill replaces a standalone `compile-module` prompt. A card is a self-contained
**Zero-Exploration Task**: everything needed is in the card plus `luz-context`.

## 1. Load context (in this order, nothing else)
1. Read the card in Trello (title, description, checklist, labels). The card is authoritative for scope.
2. Load skill `luz-context` and ONLY the `references/*.min.md` files listed in the card's **Contracts** line.
3. Load the governance skills: `scad-containment-protocol`, `scad-token-efficiency`, `luz-git-ci`, `luz-testing`, `scad-lifecycle-state`.
4. Do NOT read the human specs (`specs/*.md`) unless the card or a reference is ambiguous. If ambiguous, stop and ask the architect; never guess a contract.

## 2. Preconditions
- Every card in **Blocked by** must be in the Trello `Done` list (or merged to `main`). If not, report BLOCKED and stop.
- If the card touches a gap marked `G-xx OPEN` in `references/decisions.min.md`, ask the architect before coding.
- Move the card to `In Progress` and create branch `card/LW-NNN-<short-slug>` from up-to-date `main`.

## 3. Implement
- Create/modify ONLY files in the card's **Isolation Boundary**. Tests for those files are always in scope.
- Follow the embedded contracts byte-for-byte (type names, JSON tags, method signatures, error codes).
- A new third-party dependency not covered by an accepted ADR is forbidden: stop and request an ADR card.
- Write tests first where practical (see `luz-testing`).

## 4. Verify (all must pass)
- Go: `go vet ./<pkg>/...` and `go test -race ./<pkg>/...` for every touched package.
- Frontend: `cd frontend && npm run type-check` and `npm run test -- --run` (Vitest) when TS/Vue is touched.
- `git diff --name-only main...` lists only files inside the Isolation Boundary.
- Tick each checklist item of the card's "Acceptance Criteria" in Trello only after it is proven by a command or test.

## 5. Deliver
- Commit (Conventional Commits, card id in subject), push, open PR to `main` titled `[MODULE] LW-NNN <card title>`.
- PR body: summary, verification commands + results, containment reports (if any), derived decisions taken.
- Move card to `Review`; comment the PR link on the card.
- Never merge your own PR. Review and merge are done by the `scad-reviewer` agent (or the architect on ESCALATE);
  on REQUEST CHANGES, fix in the same branch and ask for a new review.
