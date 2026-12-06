# SCAD Entrypoint: Luz Writer

This repository strictly follows **SCAD (Spec-Compiled Agentic Development)**
(<https://github.com/benyallan/spec-compiled-agentic-development>).

## Ground rule for agents and contributors
No feature, dependency or structural change is written directly into the source code unless it is first
specified. The specifications are the **Single Source of Truth**; the code in `internal/` and `frontend/` is an
artifact compiled from them.

The full human-written specifications are maintained by the architect outside this repository. What is versioned
here is their **compiled form**, which is what agents and contributors must follow:

- `.claude/skills/luz-context/SKILL.md` — compiled global context (AI_CONTEXT.min): stack, invariants, package map,
  conventions and the module contract index.
- `.claude/skills/luz-context/references/*.min.md` — compiled contracts per module.
- `.claude/skills/luz-context/references/decisions.min.md` — derived decisions (D-xx) and open gaps (G-xx).

If the compiled contracts do not answer a question, **stop and ask** (open gaps G-xx are never filled by guessing).
A contract change is first made in the specs, then recompiled into these references in the same PR.

## Normative index (compiled references)
| Spec (source, outside repo) | Compiled reference | Scope |
|---|---|---|
| `00-MASTER-ARCHITECTURE` | `luz-context/SKILL.md` | Constitution, microkernel philosophy, mandatory stack, marketplace/licensing model, global invariants |
| `01-WORKSPACE-TREE-AND-PANES` | `references/01-workspace.min.md` | On-disk project layout, N-level node tree, build compositions, multi-pane / multi-monitor layout |
| `02-AST-AND-SEMANTIC-PROPERTIES` | `references/02-ast.min.md` | Closed TipTap schema, declarative Godot-4-style Inspector, block/span properties, cross-references, native footnotes |
| `03-ENGINE-REGISTRY-AND-SOLVER` | `references/03-solver.min.md` | TeX engine registry (`lualatex` default, `xelatex`, `pdflatex`), declarative preamble catalog, topological DAG solver |
| `04-PREFLIGHT-AND-EXPORT-PROFILES` | `references/04-export.min.md` | Pre-flight static analyzer for custom TeX, unified export profiles, one-click batch export with `pageCount` extraction |
| `05-PLUGIN-SDK-AND-EXTENSION-POINTS` | `references/05-plugins.min.md` | Signed `.luzplugin` packages, offline-first licensing, `goja` + `iframe` sandbox, namespaced `pluginData`, the 6 Extension Points |
| `06-WAILS-IPC-CONTRACTS` | `references/06-ipc.min.md` | Exact Go ↔ Vue contracts (`internal/bridge`), multi-monitor `EventHub`, partitioned locks, atomic writes |

## Compilation protocol
Work is sliced into atomic task cards (`LW-NNN`) on the project's Trello board. Each card embeds its contract,
isolation boundary, dependencies and acceptance criteria.

- Implement a card: skill `.claude/skills/scad-execute-card`.
- Author or split cards: skill `.claude/skills/scad-task-card`.
- Review and QA (diagnosis only): skill `.claude/skills/scad-qa-diagnostic`.
- Review and merge a card PR: agent `.claude/agents/scad-reviewer` (merges only on `Verdict: APPROVE`).
- Always apply: `scad-containment-protocol`, `scad-token-efficiency`, `scad-lifecycle-state`, `luz-git-ci`, `luz-testing`.

See `CLAUDE.md` for the agent entrypoint.
