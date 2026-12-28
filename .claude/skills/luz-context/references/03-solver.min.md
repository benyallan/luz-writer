# 03-SOLVER.min — src: specs/03-ENGINE-REGISTRY-AND-SOLVER.md
PKGS:internal/compiler/engines,internal/compiler/solver,frontend/src/components/preamble
GOAL:no raw preamble editing by default;declarative catalog + deterministic DAG solver;engine switch recomputes availability live;plugins add options safely

## CAPABILITIES (§2.1)
opentype_fonts|margin_protrusion|font_expansion|native_utf8|bidi_rtl|lua_scripting

## ENGINES (§2.2)
lualatex(default=true):all 6 caps;microtype protrusion=true,expansion=true;fontspec
xelatex:opentype_fonts,margin_protrusion,native_utf8,bidi_rtl;fontspec;microtype expansion=false forced
pdflatex:margin_protrusion,font_expansion(Type1);no fontspec/system fonts;auto inject \usepackage[utf8]{inputenc}+\usepackage[T1]{fontenc}
PROBE(§2.3):at startup+on demand check binaries(PATH or embedded portable e.g. TinyTeX) version=>EngineStatus{engineId,displayName,isDefault,available,binaryPath,version,capabilities[]}(D-06)

## PreambleOption (§3)
```go
type PreambleOption struct{ID string `json:"id"`;Namespace string `json:"namespace"`;Category string `json:"category"`;Label string `json:"label"`;Description string `json:"description,omitempty"`;Control string `json:"control"`/*toggle|select|text|number|dimension|font-picker*/;DefaultValue any `json:"defaultValue"`;Choices []OptionChoice `json:"choices,omitempty"`;Hidden bool `json:"hidden,omitempty"`;RequiredCapabilities []string `json:"requiredCapabilities,omitempty"`;ExcludedEngines []string `json:"excludedEngines,omitempty"`;EngineNotes map[string]string `json:"engineNotes,omitempty"`;Weight int `json:"weight"`;Requires []string `json:"requires,omitempty"`;ConflictsWith []string `json:"conflictsWith,omitempty"`;Before []string `json:"before,omitempty"`;After []string `json:"after,omitempty"`;EmitByEngine map[string]string `json:"emitByEngine"`/*engineId or "*" fallback;Go text/template over {Value},D-33*/}
```
OptionChoice{value,label}(derived)
ID convention(derived):"<namespace>.<name>" e.g. core.geometry,core.hyperref

## WEIGHT BANDS (§3.1)
100-149 class/global(\documentclass[..]{book|article|report|memoir})
150-199 geometry(trim,mirrored margins,bleed)
200-249 encoding/fonts/lang(inputenc/fontenc pdflatex;fontspec lua/xe;babel,its default comes from the project defaultLanguage D-43;csquotes)
250-399 typography(microtype,setspace,indentfirst vs parskip)
400-499 core AST infra(xcolor,graphicx,booktabs,tabularx,ulem normalem)
500-699 domain/plugins(paracol,biblatex,amsmath,amsthm,custom envs)
700-899 headers/titles/toc(fancyhdr,titlesec,titlepage D-42,tocloft,tocdepth)
900-999 mandatory post-load(hyperref,bookmark,cleveref)

## SOLVER 4 STAGES (§4) input:engineId,userValues map[string]any
S1 FILTER:engineId in ExcludedEngines OR missing RequiredCapability=>DisabledByEngine=true,reason=EngineNotes[engineId]|missing cap;emits nothing;engine-exclusive options(e.g. core.legacy_encoding on pdflatex) auto-on if defaultValue==true
S2 REQUIRES:for active option(bool true or non-nil/non-empty) walk Requires transitively;inactive dep D=>activate with DefaultValue,AutoActivatedBy[D]=requirer(UI badge);dep DisabledByEngine=>cascade disable dependent with diagnostic;inactive dep whose defaultValue means "no value"(D-33) and whose template on this engine is not verbatim(has "{{")=>never activated:its requirers,transitively,get Active=false(NOT DisabledByEngine,user value kept) with ValidationIssue{warning,REQUIREMENT_NO_VALUE,OptionA=option switched off,OptionB=option with no value}(LW-307)
S3 CONFLICTS:active pair A,B where B in A.ConflictsWith or vice versa;interactive=>ValidationIssue{Severity:"conflict",OptionA,OptionB};batch=>abort .tex for that profile with structured error before compiler
S4 TOPO:DAG edges:R in X.Requires=>R->X;B in X.Before=>X->B;A in X.After=>A->X;Kahn with min-heap key(Weight ASC,ID ASC);click order NEVER changes output;cycle=>ErrCyclicPreambleDependency{nodes[]}(bridge ERR_CYCLIC_DEPENDENCY)
OUTPUT:preamble.generated.tex
SolveResult(D-06 derived){engineId,options:[{id,active,value,disabledByEngine,disabledReason?,autoActivatedBy?}],issues:[ValidationIssue],orderedIds:[],preambleTex}

## AST AUTO-ACTIVATION (§5) hidden infra options
textColor anywhere=>core.xcolor(\usepackage[HTML]{xcolor})|underline/strike=>core.ulem(\usepackage[normalem]{ulem})|bookImage=>core.graphicx|table=>core.booktabs+core.tabularx|crossRef/externalLink=>core.hyperref(weight 910)

## CUSTOM PREAMBLE BYPASS (§6)
profile customPreambleFile!=null=>skip preamble.generated.tex,link author file;Pre-flight MANDATORY(engine compat+package order) before TeX run
