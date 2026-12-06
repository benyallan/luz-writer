# Luz Writer

Offline-first desktop editorial microkernel: structured multi-document writing, semantic annotations,
deterministic TeX typesetting (LuaLaTeX by default) and one-click batch export (PDF, EPUB 3, TeX bundle),
with a domain-agnostic core extended by signed, sandboxed plugins.

Built with Go + [Wails v2](https://wails.io) and Vue 3 (TypeScript, Pinia).

## Development

Toolchain versions are pinned in `.tool-versions` (asdf).

```bash
wails dev          # live development
wails build        # production build (build/bin/)
go test -race ./...
cd frontend && npx vue-tsc --noEmit
```

Linux builds require the WebKitGTK development packages listed in `wails doctor`.

## Contributing

This project follows **SCAD (Spec-Compiled Agentic Development)** — see `SCAD.md` and
<https://github.com/benyallan/spec-compiled-agentic-development>.
Work is sliced into atomic cards (`LW-NNN`); agent rules and compiled contracts live in `.claude/skills/`.

## License

Apache License 2.0 — see `LICENSE` and `NOTICE`.
