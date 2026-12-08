# DECISIONS.min — derived decisions (D-xx, applied until architect overrides) + open gaps (G-xx, need architect answer)
# Status legend: APPLIED=cards built on it;OPEN=card must stop and ask if it hits this

D-01 APPLIED:BuildComposition.mode canonical="merged"|"split_per_node"(spec01 JSON/Go comment says "split_per_root_selection";spec01 §3.1+spec04 say split_per_node)
D-02 APPLIED:ExportProfile,PageGeometry,PreambleSourceKind,PluginDataMap live in internal/domain/workspace(avoid workspace<->exporter import cycle);internal/exporter uses type aliases
D-03 APPLIED:AST->LaTeX emitter+EscapeTeX in internal/compiler/texgen(not listed in spec module targets)
D-04 APPLIED:shared utilities internal/platform/ids(ULID),internal/platform/fsutil(AtomicWriteFile,SafeJoin)
D-05 APPLIED:search index package internal/search(spec06 references search.*)
D-06 APPLIED:Go DTOs not defined in specs are derived by their card,JSON camelCase mirroring spec TS/JSON:WorkspaceSessionState,EngineConfiguration,ast.NodeDocument,ast.PropertyDescriptor,engines.EngineStatus,solver.SolveResult,plugins.InstalledPluginInfo,plugins.EntitlementStatus,marketplace.CatalogPage,ast.AnnotationProposal,search.SearchMatch
D-07 APPLIED:event topics export:started,export:preflight(spec04 §4.1) added to spec06 canonical table
D-08 APPLIED:DeleteNode removes whole subtree+its node files;blocked if result has 0 content nodes
D-09 APPLIED:3rd-party Go deps need ADR before use(card LW-004):ULID,WebSocket,license token(JWT|PASETO),PDF page count(own minimal parser preferred);goja is spec-named
D-10 APPLIED:annotation layer modes endnote/margin require hidden core preamble options(endnotes pkg,marginnote)
D-11 APPLIED:frontend toolchain upgraded from Wails template(Vite3/TS4.6) to current Vite/TS/vue-tsc+Vitest+ESLint
D-12 APPLIED:node slugs unique project-wide(auto suffix -2,-3);slugify ASCII-fold lowercase kebab
D-13 APPLIED:MoveNode newParentID ""=root;moving node into own subtree=>ERR_VALIDATION_FAILED
D-14 APPLIED:plugin frontend assets served via Wails AssetServer handler path /plugins/<id>/... (and companion server for pop-outs)
D-17 APPLIED(architect 2026-12-06):preflight rule PF-LNK-007 restricts externalLink schemes to https/http/mailto
D-18 APPLIED(architect 2026-12-06):author text prints exactly as typed;EscapeTeX neutralises TeX ligatures and babel shorthands ("=>\textquotedbl{},'=>\textquotesingle{},`=>\textasciigrave{},<<,>>,,,,--,!`,?` broken with {});typographic quotes/dashes come from the editor as Unicode
D-19 APPLIED(architect 2026-12-06):PreFlightDiagnostic.line is 1-based;column is 1-based in UTF-16 code units (matches JS strings/editor);Go lexer computes it, frontend uses it as-is
D-20 APPLIED(architect 2026-12-07,amended 2026-12-07):preflight lexer has two modes;Lex keeps verbatim handling and % comments for structural rules(PF-SYN-003);LexRaw hides nothing(no verbatim,% emitted as a 1-char token and the rest of the line lexed normally,@ never a letter;keeps ^^ decoding,D-19 columns) and is the only input of security rules(PF-DOC-006 \write18);false positives inside verbatim and % comments are accepted,misses are not;catcode changes and control-sequence indirection,which no lexer can follow,are reported by PF-DOC-006 as warning
D-16 APPLIED:ADR-0001 Accepted:license token=PASETO v4.public;PDF pageCount=own parser;TipTap v2.27.3
D-15 APPLIED:card IDs LW-NNN;branch card/LW-NNN-<slug>;Conventional Commits "feat(<module>): ... [LW-NNN]"

G-01 CLOSED(architect,ADR-0001):go.mod language floor is "go 1.26" (matches .tool-versions golang 1.26.0)
G-02 OPEN:no IPC method persists project engineConfig(defaultEngine,preambleOptions,customPreambleFile);proposed TypographyBridge.SaveEngineConfig(workspace.EngineConfiguration)error
G-03 OPEN:{projectSlug} token but manifest has no slug field;interim=slugify(title)
G-04 OPEN:UpdateNodeMetadata cannot toggle hasContent;no IPC to convert group<->content node
G-05 OPEN:companion "<16ms latency" target has no measurement method;treated as non-blocking perf goal
G-06 OPEN:marketplace base URL/auth/API schema unspecified;client built against interface+mock server only
G-07 CLOSED(architect):ErrInternal="ERR_INTERNAL" is the 11th ErrorCode;MapError fallback for any unmapped error;message is generic+sanitised(no paths,no stack),cause logged Go-side only
G-08 OPEN:EngineConfiguration.customPreambleFile(project) vs ExportProfile.customPreamblePath(profile) precedence undefined;interim=profile wins
D-21 APPLIED(architect 2026-12-07):PF-DOC-006 is an allowlist, not a denylist:anything not plainly safe in an injectable custom preamble is an error(\write stream literal 0..15,file args literal text without | or control sequences,\begin/\end args literal);NUL/DEL dropped before matching;Lua is forbidden in injectable custom preambles(\directlua,\luaexec,\luadirect,\latelua,luacode envs => error) because -no-shell-escape does not disable Lua package.loadlib and Lua cannot be analysed;Lua-dependent features go through signed plugins/solver presets;amended 2026-12-07:\openout is forbidden(write-then-input bypass);expl3 Lua/shell/primitive forms(\lua_*,\sys_shell_*,\tex_*:D) are errors;package-loading commands(\usepackage,\RequirePackage,\LoadClass,\@input@) need literal args;name wrappers(\@nameuse,\UseName,\use:c,\cs:w) are warnings like \csname
D-22 APPLIED(architect 2026-12-07):PF-DOC-006 is best-effort static defence;TeX is Turing-complete so no static rule is complete;the security boundary is the TeX run itself(I-04 hardened by ADR-0002:kpathsea openout_any=p,openin_any=p,shell_escape=f,lualatex restrictions,OS sandbox where available);bypasses that need write-then-reread(\write to .aux,expl3 \iow_open/\file_input),indirection or expansion are PF-DOC-006 warnings(LW-118),not errors
D-23 APPLIED(architect 2026-12-07):ExportProfile.pageGeometry is validated and used only for TeX formats(pdf,tex-bundle);epub profiles may carry the zero geometry
D-24 APPLIED(architect 2026-12-07):anchorId/targetAnchorId charset is [A-Za-z0-9._:-](validator LW-014);any editor input that creates anchors must slugify to this set
D-25 APPLIED(architect 2026-12-08):reverse-DNS namespace/plugin id = >=2 dot-separated segments,each [a-z0-9-]+(lowercase);"core" is the only single-segment namespace;one shared validator used by solver(PreambleOption.namespace) and ast(PropertyDescriptor.namespace)
D-26 APPLIED(architect 2026-12-08):select options are always {value:string,label:string};a numeric attr edited by a select(e.g. tocLevel 1..4) keeps a number in the AST and number defaultValue,options carry the decimal string("1".."4");the Inspector converts with Number() on write and String() on read
D-27 APPLIED(architect 2026-12-08):semanticSpan.role is edited by a select whose options are the span roles contributed by plugins(EP-03 structuralRoles);core declares no span roles,so the core catalog omits the span role descriptor and LW-070 adds it once >=1 plugin span role is registered;no free-text role input
D-28 APPLIED(architect 2026-12-08):PropertyDescriptor rules:key matches [A-Za-z][A-Za-z0-9_]*;options allowed only on control=select,values non-empty and unique,labels non-empty;visibleWhen.key names another key of the same target+namespace(existence checked when descriptors are merged,LW-070)
D-29 APPLIED(architect 2026-12-08):plugin.json contributes.panels item = PanelContribution{id:"<pluginId>.<segment>",title:string non-empty};id is the targetId of a WorkspaceTab kind 'plugin-panel';a non-empty panels list requires entrypoints.frontend(all panels of a plugin share dist/panel.html)
D-30 APPLIED(architect 2026-12-08):contributes.structuralRoles stays string[];each plugin role is valid for both BlockAttrs.role and semanticSpan.role(EP-03);the D-27 span-role select lists every role contributed by active plugins
D-31 APPLIED(architect 2026-12-08):EP-06 proposals are stored as Annotation kind="suggestion" in NodeDocument.annotations[] with optional fields originalText,proposedText,rationale,status(pending|accepted|rejected),omitempty and only allowed when kind=suggestion;"anchored text"=the next len(originalText) runes(Unicode code points,not grapheme clusters) after the annotationAnchor inside the same block,crossing mark boundaries;the span also ends at hardBreak,footnote and another annotationAnchor(never crosses them nor a block boundary);empty originalText is invalid(ERR_VALIDATION_FAILED);mismatch=>stale=>ERR_VALIDATION_FAILED;accept replaces exactly that span with proposedText keeping the marks of the first replaced rune
