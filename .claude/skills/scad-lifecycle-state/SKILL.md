---
name: scad-lifecycle-state
description: SCAD lifecycle rule (PRE-PROD vs PROD) adapted to Luz Writer persisted file formats - project.luz.json, nodes/*.ast.json, .luz-workspace.json, plugin.json and .luzplugin. Use before changing any persisted schema, JSON struct tag, schemaVersion or on-disk layout.
---

# SKILL: Lifecycle State Awareness (persisted formats)
Luz Writer has no database: its "schema" is the set of **user-owned files on disk**. Changing a struct tag or
layout can corrupt or orphan an author's manuscript, so this rule is CRITICAL.

## State check
Read `STATE:` in `luz-context`. If missing or ambiguous: HALT and ask the architect.

Persisted formats covered: `project.luz.json`, `nodes/<id>.ast.json`, `.luz-workspace.json`, `plugin.json`,
`.luzplugin` layout, license vault files, any `schemaVersion` field.

## STATE:PRE-PROD (current)
- `schemaVersion` stays `"1.0.0"`; fields and JSON tags may change if the spec/card says so.
- Test fixtures and golden files under `testdata/` may be regenerated when the contract changes (say so in the PR).
- Still mandatory: `pluginData` round-trip preservation and atomic writes. These are invariants, not lifecycle choices.

## STATE:PROD (after first public release)
1. Never rename/remove a JSON field or change its meaning in place.
2. Every change is **additive**: new optional fields with safe defaults.
3. Breaking change => bump `schemaVersion` + add a migrator `internal/domain/<x>/migrate/v<from>_to_<to>.go`
   that upgrades on open, keeps a backup `<file>.bak.<ulid>`, and is covered by fixture tests of the old version.
4. Readers must accept every previously released `schemaVersion`.
5. Never delete or rewrite user files destructively (no "reset project" behaviours).

## Self-check
- [ ] Confirmed STATE.
- [ ] If PROD: no field removed/renamed; migrator + old-version fixture tests present.
- [ ] `pluginData` round-trip test still passes for every touched format.
