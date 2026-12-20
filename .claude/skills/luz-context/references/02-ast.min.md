# 02-AST.min — src: specs/02-AST-AND-SEMANTIC-PROPERTIES.md
PKGS:internal/compiler/ast,internal/compiler/texgen(D-03),frontend/src/editor,frontend/src/components/inspector
PHILOSOPHY:JSON AST(git-friendly) under hood;Godot-4-style Inspector driven by declarative PropertyDescriptor(core+plugins);author may put many chapters in one file via block role

## FILE nodes/<id>.ast.json (§2)
NodeDocument{schemaVersion:"1.0.0",nodeId,doc:{type:"doc",content:[Block]},annotations:[Annotation],pluginData}
Block(TipTap JSON){type,attrs?,content?,marks?,text?}
Annotation{id,layer,anchorId(=annotationAnchor.id),authorType:"user"|"plugin",authorId,kind:"comment"|"suggestion",body,resolved,pluginData,originalText?,proposedText?,rationale?,status?:"pending"|"accepted"|"rejected"}(suggestion fields only for kind=suggestion,D-31)

## PropertyDescriptor (§3)
```ts
type PropertyControlKind='toggle'|'text'|'select'|'color'|'number'|'anchor-picker'|'url'
interface PropertyDescriptor{key:string;namespace:'core'|string/*reverse-DNS*/;target:'block'|'span';group:string;label:string;description?:string;control:PropertyControlKind;defaultValue:unknown;options?:{value:string;label:string}[];visibleWhen?:{key:string;equals:unknown}}
```
STORAGE:namespace core=>attrs[key];plugin=>attrs.pluginData[ns][key]
UNKNOWN_ATTRS:core attr keys this version does not know survive load,edit and save unchanged,in Go and in the editor(D-47)
PLUGIN_INTS:pluginData integers outside +-(2^53-1) must be strings;a number there=>ERR_VALIDATION_FAILED on save(D-47)

## BLOCK ATTRS core (§4.1) on paragraph|heading|blockquote|semanticContainer
role:string="none"(select:none,chapter,section,subsection,epigraph,verse,+plugin roles)(chapter/section/subsection only on paragraph|heading,D-32)
includeInToc:bool=false(toggle)
tocLevel:1..4=1(select:chapter,section,subsection,subsubsection)
tocTitle:string|null=null(text;null=>block text)
anchorId:string|null=null(text;emit \label{id})
textColor:string|null=null(color hex;emit \textcolor[HTML]{RRGGBB}{...})
textAlign:"inherit"|"left"|"center"|"right"|"justify"="inherit"
pluginData:{}

## INLINE MARKS (§4.2)
bold=>\textbf{}|italic=>\emph{}|underline=>\uline{}|strike=>\sout{}|code=>\texttt{}|superscript=>\textsuperscript{}|subscript=>\textsubscript{}
semanticSpan{textColor?,role?,anchorId?,pluginData?}:color=>\textcolor[HTML]{..}{..};role=>\luzspan{role}{..};anchorId=>\phantomsection\label{id} at span start
externalLink{url,title}=>\href{EscapeURL(url)}{..}
crossRef{targetNodeId,targetAnchorId,displayMode:"selection"|"target-title"|"page-number"|"section-number"}
 selection=>\hyperref[a]{text}|target-title=>\nameref{a}|page-number=>\pageref{a}|section-number=>\ref{a}
 editor:Ctrl+Click(or inspector button)=>navigate to node+anchor(optionally side pane)

## FOOTNOTE inline node (§5)
{type:"footnote",attrs:{id:ULID,pluginData},content:[inline text w/ marks incl crossRef/externalLink]}
UX:insert marker after selection+popover/synced panel rich edit
TeX:\footnote{compiled content} glued right after reference text

## OTHER NODES (§6)
sceneBreak{ornament:"asterism"|"blank"|"line"}
bookImage{assetPath(under assets/),caption,widthPercent,anchorId}
bulletList/orderedList(+listItem)=>itemize/enumerate
table(+tableRow,tableCell,tableHeader)=>tabularx+booktabs
annotationAnchor{id} inline,invisible in output;anchors annotations[] and plugin proposals
CLOSED_SCHEMA(derived):doc,paragraph,heading,blockquote,semanticContainer,sceneBreak,bookImage,bulletList,orderedList,listItem,table,tableRow,tableCell,tableHeader,text,hardBreak,footnote,annotationAnchor;marks=bold,italic,underline,strike,code,superscript,subscript,semanticSpan,externalLink,crossRef;anything else=>ERR_VALIDATION_FAILED

## EMISSION (§7)
1 EscapeTeX every text node BEFORE wrapping
2 MARK NESTING inner->outer:code>superscript/subscript>italic>bold>underline>strike>semanticSpan(role/textColor)>crossRef/externalLink>anchorId
3 BLOCK ROLE:chapter=>\chapter{} (\chapter*{} if !includeInToc)|section=>\section{}/*|subsection=>\subsection{}/*|epigraph=>\begin{luzepigraph}..\end{luzepigraph}|verse=>\begin{luzverse}..\end{luzverse}|plugin role=>\begin{luzblock}{role}..\end{luzblock} or \luzrole{role}{..}
TOC:tocTitle!=null=>use as toc/header title;includeInToc on non-structural role=>\addcontentsline at tocLevel
