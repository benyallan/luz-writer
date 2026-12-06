---
name: scad-containment-protocol
description: Mandatory SCAD rule for pre-existing failures - what to do when tests, builds, linters or type-checks fail for reasons outside the active card. Use whenever any check fails while working on a Luz Writer card, before touching any file outside the card scope.
---

# SKILL: Pre-Existing Failure Containment Protocol
Enforcement: MANDATORY for every coding, refactoring and CI-verification agent.

## Inviolable rules
1. **Strict card boundary:** create/modify/delete only files listed in the active card's Isolation Boundary (plus their direct tests).
2. **Zero out-of-scope fixes:** a failure in a file outside the boundary is NOT yours to fix.
3. **Zero test weakening:** never comment out, `t.Skip`, `it.skip`, loosen assertions, update golden files to hide a regression, or delete existing tests to make CI green.

## Decision tree when a check fails
1. Isolate the cause with `git status`, `git diff --stat main...` and the failing file path.
   - **Case A (in scope):** caused by your changes -> fix your implementation/tests.
   - **Case B (pre-existing / out of scope):** untouched by your card -> continue below.
2. Revert any accidental edits outside the boundary.
3. Prove your own work in isolation: `go test -race ./<your-pkg>/...` or the targeted Vitest file.
4. Emit this report at the end of your answer AND as a comment on the Trello card:

```markdown
### PRE-EXISTING FAILURE DETECTED (CONTAINMENT TRIGGERED)
- **Active Card ID:** LW-NNN <title>
- **Failing Test / Check:** `<test name or command>`
- **Affected File(s):** `<path:line>`
- **Observed Error (summary):** <root message + top 5 app frames>
- **Containment Action Taken:** Unrelated code and tests untouched. In-scope tests for LW-NNN pass in isolation.
- **Recommended Action:** New bug-fix card, or resolve dependency <LW-XXX>.
```

5. If the failure does not stop your card from compiling/running in isolation -> move the card to `Review` with the warning in the PR.
   If it prevents compilation or execution -> move the card to `Blocked`, comment the report, stop.

## Self-check before finishing
- [ ] `git diff --name-only main...` ⊆ card Isolation Boundary.
- [ ] No pre-existing test weakened, skipped or deleted.
- [ ] Every out-of-scope failure documented with the report above.
