---
name: scad-token-efficiency
description: SCAD token economy and structural navigation rules for Luz Writer - no blind repo scans, symbol/AST-first lookup, compressed command output (RTK). Use on every coding, review or QA task in this repository.
---

# SKILL: Token Economy & Structural Codebase Navigation
Enforcement: MANDATORY.

## Rules
1. **Card + `luz-context` are authoritative.** Do not explore the repository to "understand the architecture".
2. **No blind scans:** never dump directories or read unrelated modules. Never `cat` generated code (`frontend/wailsjs/**`) or `node_modules`.
3. **Symbols, not files:** locate symbols with `go doc <pkg>.<Symbol>`, `gopls` (definition/references), or `rg -n '<symbol>' --type go internal/<pkg>`; for TS use `rg --type ts` scoped to `frontend/src/<area>`. If a `graphify-out/` knowledge graph exists, query it first.
4. **Read line ranges only:** symbol location + ~20 lines of context, not whole files.
5. **Interfaces over implementations:** read the interface/contract file of a dependency, never its adapter internals.

## Shell output compression
- Route commands through `rtk` when installed (`rtk git diff`, `rtk go test ./...`); a hook may already rewrite them.
- Quiet by default: `go test -race ./internal/x/...` (no `-v` unless debugging one test), `npm run test -- --run --reporter=dot`, `npm install --no-audit --no-fund --silent`.
- On failure, keep the root error and the top 5 application frames; never paste full logs. TeX logs: extract lines starting with `!` and `l.<n>`.

## Context hygiene
- Do not re-read `specs/*.md` (human prose); use `luz-context/references/*.min.md`.
- Before finishing: `git diff --stat main...` first, then full diff only of your own files.

## Self-check
- [ ] Only card context + compiled references used.
- [ ] No full-file reads where a symbol/range lookup sufficed.
- [ ] All test/build/git output compressed or quiet.
