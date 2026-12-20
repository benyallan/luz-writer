---
name: luz-context
description: Compiled SCAD context (AI_CONTEXT.min) for Luz Writer Core v1 - stack, invariants, package map, conventions and module contract index. Load FIRST before writing, reviewing or planning any Luz Writer code, and load the matching references/*.min.md for the module a card touches.
---

# SCAD_COMPILED_CONTEXT v1.0 — LUZ WRITER CORE v1
# Source: specs/00..06 (human SSOT, PT-BR, not versioned). Recompile on any spec change.
STATE:PRE-PROD # persisted schemas (project.luz.json, *.ast.json, plugin.json) editable freely; no migrators required yet
PROJECT:LuzWriter;Kind=OfflineFirstDesktop;Model=EditorialMicrokernel(DomainAgnosticCore+Plugins)
REPO:github.com/benyallan/luz-writer;GoModule=github.com/benyallan/luz-writer;Lang(repo)=EN;Lang(UI default)=pt-BR

# 1. STACK (closed; any new lib/framework => ADR in docs/adr/ BEFORE use)
STACK:Host=Go1.26(go.mod "go 1.26",G-01)+WailsV2(v2.11);FE=Vue3(<script setup lang="ts">)+Pinia;TS=strict,NO any;UI=RekaUI(custom comps);Editor=TipTap v2.27.3(closed JSON AST,ADR-0001);TeX=lualatex(default)|xelatex|pdflatex;PluginBackend=goja(pure Go);PluginFE=iframe sandbox="allow-scripts"+MessageChannel
FORBIDDEN_UI_LIBS:shadcn-vue,vuetify,quasar,flowbite
ADR_PENDING(D-09):ulid lib,websocket lib,license token lib(JWT|PASETO),PDF pageCount strategy
VERSIONS:asdf .tool-versions(golang 1.26.0;nodejs lts)

# 2. CORE vs PLUGINS
CORE_DOES:structured editing,N-ary node tree,multi-pane,semantic props+annotations,engine registry+preamble solver,preflight,export profiles+batch export,extension points
CORE_NEVER:genre rules(novel/ABNT/bible),market presets,cover/spine calc,advanced search UX,AI review,network calls
EXTENSION_FIRST:every data model/event/index ships plugin-ready(pluginData everywhere,typed EPs)

# 3. GLOBAL INVARIANTS (inviolable)
I-01:Vue NEVER touches FS/process/env;all via typed DTO methods in internal/bridge
I-02:project=readable dir(project.luz.json,nodes/*.ast.json,assets/,preambles/,exports/);no opaque binary DB
I-03:EVERY AST text -> EscapeTeX(\ { } $ & # ^ _ % ~) before any macro wrap;URLs -> EscapeURL
I-04:TeX subprocess ALWAYS in isolated build dir with -no-shell-escape -interaction=nonstopmode -halt-on-error;max 3 passes;env built only from the ADR-0002 §2 allowlist,never inherited(openout_any=p,openin_any=p,shell_escape=f,HOME=build dir,TEXMFOUTPUT never set);never --safer,--nosocket,-output-directory,-recorder;Unix passes start via the self re-exec trampoline(rlimits,no_new_privs,Landlock on Linux);no OS sandbox + (custom TeX or imported fonts,warm-up included) ⇒ per-project trust confirmation,declined ⇒ that export blocked(ADR-0002,D-38)
I-WS-01:new project => manifest+1st content node;deleting LAST content node => ERR_LAST_NODE_PROTECTED
I-WS-02:UI state(windows,splits,tabs) ONLY in .luz-workspace.json,never project.luz.json
I-WS-03:node file name = nodes/<node.id>.ast.json;rename changes title only
PLUGINDATA:pluginData{"<reverse-dns-id>":{...}} on manifest,NodeItem,every AST block/footnote,SemanticSpan,Annotation,ExportProfile,BuildCompletedEvent;Core preserves byte-semantically intact on read/move/write;unknown namespaces silently kept;plugin touches ONLY own namespace
ATOMIC_WRITE:write <file>.tmp.<ulid> -> fsync -> os.Rename (manifest,session,node docs)
LOCKS:NodeLockRegistry map[nodeID]*sync.RWMutex;export/index=RLock;SaveNodeDocument=Lock(node only)
PATHS:all user-controlled paths resolved via SafeJoin(projectRoot);reject ".."/abs escape => ERR_PATH_TRAVERSAL
OFFLINE:Core 100% offline;network only via plugin permission network:https through Go-mediated client

# 4. PACKAGE MAP (DERIVED decisions marked D-xx; see spec-gaps)
internal/platform/ids:ULID gen(D-04)
internal/platform/fsutil:AtomicWriteFile,SafeJoin(D-04)
internal/platform/filemanager:Reveal(path) shows a file in the OS file manager(D-45)
internal/platform/textfold:the only importer of golang.org/x/text(ADR-0001 #8)
internal/domain/workspace:ProjectManifest,NodeItem,Author,EngineConfiguration,BuildComposition,CompositionSelection,ExportProfile,PageGeometry,PluginDataMap,WorkspaceSessionState(D-02,D-06)
internal/workspace:project repo,tree ops,composition resolver,node doc store,session store,locks
internal/workspace/companion:127.0.0.1 HTTP+WS companion server
internal/compiler/ast:NodeDocument,node/mark types,validator,PropertyDescriptor,anchor index
internal/compiler/texgen:EscapeTeX,AST->LaTeX emitter(D-03)
internal/compiler/engines:TeXEngineRegistry,EngineProbe
internal/compiler/solver:PreambleOption,catalog,4-stage solver
internal/preflight:static analyzer+rules PF-*
internal/exporter:profiles,output resolver,build dir,assembler,runner,pdf,tex-bundle,batch pool
internal/exporter/epub:EPUB 3.2 generator
internal/search:inverted index+WorkspaceQueryAPI(D-05)
internal/plugins:manifest,package verify,registry,permissions,entitlements,EPs
internal/plugins/sandbox:goja runtime
internal/plugins/marketplace:HTTPS catalog client
internal/events:EventHub
internal/bridge:5 bound services+BridgeError
frontend/src/{stores/workspace,editor,components/{inspector,preamble,export},plugins};frontend/wailsjs/go/bridge(generated,never hand-edit)

# 5. CONVENTIONS
IDS:ULID(26 chars,uppercase Crockford) for project/node/composition/profile/annotation/footnote/build ids
JSON:camelCase;Go struct tags mirror spec exactly;omitempty only where spec has it
ERRORS:domain sentinel errors(errors.Is) -> bridge maps to BridgeError{code,message,details};codes:ERR_PROJECT_NOT_OPEN,ERR_LAST_NODE_PROTECTED,ERR_PATH_TRAVERSAL,ERR_CYCLIC_DEPENDENCY,ERR_PREFLIGHT_FAILED,ERR_ENGINE_NOT_FOUND,ERR_PLUGIN_SIGNATURE,ERR_LICENSE_REQUIRED,ERR_PERMISSION_DENIED,ERR_VALIDATION_FAILED,ERR_INTERNAL
DETERMINISM:same input => byte-identical .tex/.epub content(sorted maps,stable order,no timestamps except {date} token)
CONCURRENCY:ctx.Context first param on long ops;cancellation honored;no global mutable state;all pkgs pass go test -race
EXTERNAL_PROCS:behind interface(CommandRunner) for tests;never shell=true
GO_STYLE:gofmt,go vet clean;table-driven tests;testdata/ golden files;no panics across bridge
FE_STYLE:composables+Pinia setup stores;props/emits typed;no any;wailsjs bindings wrapped by typed client(frontend/src/bridge)

# 6. MODULE CONTRACT INDEX (load only what the card needs)
references/01-workspace.min.md:manifest schema,tree,compositions,layout,companion
references/02-ast.min.md:NodeDocument,props,marks,footnote,nodes,emission
references/03-solver.min.md:engines,PreambleOption,weights,4 stages,AST auto-activation
references/04-export.min.md:ExportProfile,outputPattern,PF rules,pipelines,batch,BuildCompletedEvent
references/05-plugins.min.md:.luzplugin,plugin.json,permissions,sandbox,EP-01..06
references/06-ipc.min.md:BridgeError,5 bridges,EventHub topics,locks,atomic write
references/decisions.min.md:D-xx derived decisions + G-xx open gaps

# 7. EXECUTION DIRECTIVES
NAV_MODE:card context+this file first;AST/symbol lookup;NO full-repo scans;RTK for shell output
SCOPE_RULE:touch only card Isolation Boundary;pre-existing failures=>containment report,DO NOT FIX
VERIFY_GO:go vet ./<pkg>/... && go test -race ./<pkg>/...
VERIFY_FE:cd frontend && npm run type-check && npm run test -- --run
QA_RULE:diagnostic only;defects=>new Trello card(QA template)
GIT:branch per card(card/LW-NNN-short-slug);Conventional Commits with card id;PR into main
