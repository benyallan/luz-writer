# Architecture Decision Records

Luz Writer has a closed stack (see `luz-context` STACK). Any new Go module, npm package,
framework, binary or protocol needs an accepted ADR in this folder **before** it is used.
Implementation cards never pick libraries ad hoc: if a card needs something that no
accepted ADR covers, it stops and asks for an ADR card.

## Rules

- File name: `NNNN-kebab-slug.md`, numbered in sequence, never reused (`0001-dependency-register.md`).
- One ADR per decision or per coherent set of decisions (for example, a dependency register).
- Status lifecycle: `Proposed` -> `Accepted` | `Rejected`; later `Superseded by ADR-NNNN` or `Deprecated`.
- An ADR is accepted when the architect accepts its pull request. The status line is
  changed to `Accepted` in that PR, or in a follow-up commit before merge.
- Accepted ADRs are not rewritten. To change a decision, write a new ADR that supersedes it,
  and update the old ADR's status line only.
- Pin exact versions. Upgrading a pinned dependency within the same major version and
  license needs no new ADR, but the register table must be updated in the same PR.
- Every third-party license must be compatible with Apache-2.0, the project license.
- Everything is written in English.

## Template

Copy the block below into a new `NNNN-slug.md` file.

```markdown
# ADR-NNNN: Title

- **Status:** Proposed
- **Date:** YYYY-MM-DD
- **Card:** LW-NNN
- **Deciders:** architect (accepts via PR review)
- **Supersedes:** none
- **Unblocks:** cards that wait on this ADR (optional)

## Context

What forces are at play: the requirement or spec section, constraints (offline, pure Go,
license, determinism, Go language version), and why a decision is needed now.

## Decision

What is chosen, with exact pinned versions and licenses, and the rules for using it.
Where a trade-off is left to the architect, add an **Accepted choice:** line that is
filled in on acceptance.

## Alternatives considered

Each rejected option, and why it was rejected.

## Consequences

What becomes easier or harder: new transitive dependencies, upgrade duties, risks,
follow-up cards, and anything that would make us revisit the decision.
```

## Index

| ADR | Title | Status |
|---|---|---|
| [0001](0001-dependency-register.md) | Third-party dependency register for Core v1 | Accepted |
| [0002](0002-tex-runtime-sandbox.md) | TeX runtime sandbox (hardening I-04) | Accepted |
