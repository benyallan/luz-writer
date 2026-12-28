# 04-EXPORT.min — src: specs/04-PREFLIGHT-AND-EXPORT-PROFILES.md
PKGS:internal/preflight,internal/exporter,internal/exporter/epub,frontend/src/components/export

## ExportProfile (§1) persisted in project.luz.json exportProfiles[] (type lives in internal/domain/workspace per D-02)
```go
type PreambleSourceKind string // "solver"|"custom_file"|"plugin_preset"
type ExportProfile struct{ID string `json:"id"`;Name string `json:"name"`;Slug string `json:"slug"`;EnabledInBatch bool `json:"enabledInBatch"`;CompositionID string `json:"compositionId"`;TargetFormat string `json:"targetFormat"`/*pdf|epub|tex-bundle*/;OutputPattern string `json:"outputPattern"`;EngineID string `json:"engineId"`/*ignored for epub*/;PreambleSource PreambleSourceKind `json:"preambleSource"`;CustomPreamblePath string `json:"customPreamblePath,omitempty"`;SourcePresetID string `json:"sourcePresetId,omitempty"`;PageGeometry PageGeometry `json:"pageGeometry"`;PreambleValues map[string]any `json:"preambleValues,omitempty"`;AnnotationLayers map[string]string `json:"annotationLayers,omitempty"`/*layerId->omit|footnote|endnote|margin*/;PluginData PluginDataMap `json:"pluginData,omitempty"`}
type PageGeometry struct{TrimWidthMm,TrimHeightMm,BleedMm,MarginTopMm,MarginBottomMm,MarginInnerMm,MarginOuterMm float64;MirrorMargins bool} // json camelCase
```
ALL profiles(form,custom tex,plugin preset) same struct,all join batch
OUTPUT_PATTERN tokens:{projectSlug}{profileSlug}{nodeSlug}(required when split_per_node){date}(YYYY-MM-DD);result must stay inside project root(no ..)=>ERR_PATH_TRAVERSAL;e.g. "exports/{projectSlug}-{profileSlug}.pdf"
projectSlug:G-03 open(no manifest field)=>derived slugify(title)

## PREFLIGHT (§2) pure Go,before any compiler
PF-ENG-001 error CustomTeX:pkg/cmd incompatible with engine(fontspec,unicode-math,polyglossia,\fontspec,\setmainfont,\newfontfamily,\directlua,luacode on pdflatex;\directlua,luacode on xelatex;inputenc/fontenc[T1] on lualatex|xelatex,D-34)
PF-ORD-002 warning|error CustomTeX:hyperref loaded before geometry,setspace,titlesec,float,cleveref;ulem without normalem
PF-SYN-003 error CustomTeX:{} balance,\begin/\end pairs;ignore % comments+verbatim(uses Lex)
PF-AST-004 error Project/CustomTeX:files in bookImage,\includegraphics,\includepdf(tries x.pdf then x),\input,\include,\addbibresource exist AND inside project dir;assets/ paths accepted/rejected exactly as the build (fsutil.CheckAssetPath,shared with exporter);custom_file:project files the preamble reads(also via nested \input and the other TeX readers:\InputIfFileExists,\@@input,\@input,\@iinput,\@input@,\openin,expl3 \file_input,\file_get,\ior_open;a missing file is an error only for the commands listed first) get PF-ENG-001,PF-ORD-002,PF-SYN-003,PF-AST-004,PF-DOC-006 too;error:file type the build does not place(TeX readers:tex,ltx,sty,cls,clo,def,cfg,tikz,pgf,pdf_tex,none;\includegraphics:pdf,png,jpg,jpeg,eps;\includepdf:pdf,none;\addbibresource:bib),name the export needs(preamble,unit .tex or .pdf),names differing only in case(LW-158)
PF-REF-005 error|warning Composition+TeX:anchorId/\label unique in composition;every crossRef/\ref/\pageref target exists in compiled scope
PF-DOC-006 error|warning CustomTeX:injectable preamble safety by ALLOWLIST(D-21),best-effort;runtime sandbox is the boundary(D-22) over LexRaw tokens(nothing hidden,false positives in verbatim/% accepted)(D-20);NUL/DEL(^^@,^^?,raw 0x00/0x7F) dropped before matching;error:\begin/\end arg not literal letters[*] or equal document;\documentclass;\write(after optional \immediate)stream not a literal decimal 0..15 followed by {;\input,\@@input,\@input,\@input@,\include,\InputIfFileExists,\IfFileExists,\openin,\usepackage,\RequirePackage,\LoadClass file/package arg not literal text(no |,no control sequence,no active char,no ^^ beyond D-20 decoding);any \openout;any Lua or shell:\directlua,\luaexec,\luadirect,\latelua,luacode/luacode* envs,\ShellEscape,expl3 \lua_*,\sys_shell_*,\tex_*:D;warning:\catcode,\csname..\endcsname,\scantokens,\let/\def/\edef/\gdef/\xdef aliases of \write,\immediate,\openout,\openin,\input,name wrappers \@nameuse,\UseName,\use:c,\cs:w(D-20,D-21)
PF-LNK-007 error AST:externalLink.url scheme must be https|http|mailto(case-insens,after trim);run:(PDF /Launch),file:,javascript:,data:,other schemes,scheme-less/relative(/GoToR)=>error naming node+block;URL with >1 "#"=>warning(tail lost)(D-17)
PF-STR-008 error|warning AST:text structure the export refuses or sets badly;every format:role chapter|section|subsection on blockquote|semanticContainer=>error(D-32),title with no text(such a role on paragraph|heading,or heading with role none;footnotes are not title text)=>warning;after an error the generated TeX is not checked;pdf|tex-bundle only:lists nested too deep:>4 bulletList,>4 orderedList or >6 in total(also counts blockquote with role none=>quote and role verse=>luzverse,unless a paragraph|heading is empty or holds only annotationAnchors and has no anchorId|includeInToc;not epigraph,plugin roles,textAlign;a table goes on with the count of the list around it)=>error naming node+block,first block past the limit only;warning with custom_file(the preamble may raise the limit)(D-50)
PF-PRE-009 warning Preamble solver:issues of a solve the export goes on with(option switched off,value ignored,unknown requirement or language),every severity=>warning,file project.luz.json;pdf|tex-bundle;custom_file:the class/global category only(LW-308)
PF-RUN-000 warning Runner:composition unit with no content;no rules run on it (D-37)
```go
type DiagnosticSeverity string // "error"|"warning"|"hint"
// Line 1-based; Column 1-based in UTF-16 code units (D-19)
// preflight lexer: Lex(src) []Token treats verbatim envs as opaque (structural rules);LexRaw(src) []Token hides nothing:no verbatim,% is a 1-char token not a comment,@ never a letter;keeps ^^ decoding (security rules) (D-20)
type PreFlightDiagnostic struct{RuleCode string `json:"ruleCode"`;Severity DiagnosticSeverity `json:"severity"`;FilePath string `json:"filePath"`;Line int `json:"line,omitempty"`;Column int `json:"column,omitempty"`;Message string `json:"message"`;Suggestion string `json:"suggestion,omitempty"`;AnchorID string `json:"anchorId,omitempty"`/*anchor to open in the node of FilePath,D-45*/}
```
BLOCK_POLICY:any error=>stop THAT profile before TeX;other profiles in batch continue

## PIPELINE pdf (§3.1)
1 isolated build/<profile.id>-<runId>/;assets/ linked read-only;custom_file:project files the preamble reads placed read-only at the same relative path,in the tex-bundle too(LW-158)
2 preamble:solver|plugin_preset=>PreambleSolver(PageGeometry+PreambleValues+AST-detected reqs)=>preamble.generated.tex;custom_file=>PreFlight(CustomPreamblePath),the export emits the \documentclass line itself(solver class/global category from PreambleValues only),then includes the custom preamble(D-37)
3 body:merged=>main.tex;split_per_node=>main-<nodeSlug>.tex xN
4 run:<engineId> -no-shell-escape -interaction=nonstopmode -halt-on-error main.tex;rerun on "Rerun to get cross-references right" or .toc/.aux change;max 3 passes
5 metrics:parse PDF in pure Go=>exact pageCount;copy PDF to resolved OutputPattern
## PIPELINE epub (§3.2) native Go EPUB 3.2
zip,first entry "mimetype" STORED(uncompressed);EPUB/content.opf(DC title,creators,language,identifier+manifest);EPUB/nav.xhtml(TOC from includeInToc blocks+composition nodes);EPUB/sections/*.xhtml(XHTML5;footnote=><aside epub:type="footnote">;crossRef=>href="sec-NN.xhtml#anchor";colors;clean base CSS);EPUB/assets/*
## PIPELINE tex-bundle (§3.3)
dir or .zip:main.tex+preamble.generated.tex(or custom copy)+exact referenced assets subtree
## BATCH (§4.1)
RunBatchExport(profileIDs) or all enabledInBatch;worker pool size=min(len(profiles),runtime.NumCPU());profiles independent
events:export:started,export:preflight,export:progress,export:completed,export:failed,export:batch-finished(D-45)
## BuildCompletedEvent (§4.2) published to plugins hook onBuildCompleted
```go
type BuildCompletedEvent struct{BuildID string `json:"buildId"`;ProjectID string `json:"projectId"`;ProfileID string `json:"profileId"`;ProfileName string `json:"profileName"`;TargetFormat string `json:"targetFormat"`;OutputPath string `json:"outputPath"`;PageCount int `json:"pageCount"`/*0 for epub*/;TrimWidthMm float64 `json:"trimWidthMm"`;TrimHeightMm float64 `json:"trimHeightMm"`;BleedMm float64 `json:"bleedMm"`;DurationMs int64 `json:"durationMs"`;PluginData PluginDataMap `json:"pluginData,omitempty"`}
```
OutputPath is project-relative with "/" separators,in the event and in the plugins hook(D-45,I-01)
SPLIT:one event per produced artifact(derived)
