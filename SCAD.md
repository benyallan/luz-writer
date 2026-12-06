# SCAD Entrypoint: Luz Writer

Este repositório segue rigorosamente a metodologia **SCAD (Spec-Compiled Agentic Development)** (`https://github.com/benyallan/spec-compiled-agentic-development`).

## Regra Fundamental para Agentes e Contribuidores
Nenhuma funcionalidade, dependência ou alteração estrutural deve ser escrita diretamente no código-fonte sem antes estar formalmente especificada na pasta `specs/`. As especificações são a **fonte única de verdade (*Single Source of Truth*)**; o código em `internal/` e `frontend/` é um artefato compilado a partir delas.

## Índice Normativo (`specs/`)
1. `specs/00-MASTER-ARCHITECTURE.md` — Constituição, filosofia Microkernel, stack obrigatória, modelo de marketplace/licenças e invariantes globais.
2. `specs/01-WORKSPACE-TREE-AND-PANES.md` — Anatomia do projeto em disco, árvore N-dimensional de nós, composições de build e layout multi-pane / multi-monitor.
3. `specs/02-AST-AND-SEMANTIC-PROPERTIES.md` — Schema fechado do TipTap, Inspetor declarativo estilo Godot 4, propriedades de bloco/span, referências cruzadas e notas de rodapé nativas.
4. `specs/03-ENGINE-REGISTRY-AND-SOLVER.md` — Registro de motores TeX (`lualatex` padrão, `xelatex`, `pdflatex`), catálogo declarativo do formulário e Solver topológico DAG.
5. `specs/04-PREFLIGHT-AND-EXPORT-PROFILES.md` — Pre-flight Static Analyzer para TeX customizado, perfis unificados de exportação e One-Click Batch Export com extração de `pageCount`.
6. `specs/05-PLUGIN-SDK-AND-EXTENSION-POINTS.md` — Empacotamento `.luzplugin` assinado, licenciamento offline-first, sandbox `goja` + `iframe`, `pluginData` namespaced e os 6 Extension Points.
7. `specs/06-WAILS-IPC-CONTRACTS.md` — Contratos exatos Go ↔ Vue (`internal/bridge`), `EventHub` multi-monitor, locks particionados e escrita atômica.

## Prompt de Compilação
Para compilar qualquer módulo listado acima, utilize o protocolo definido em `prompts/compile-module.md`.
