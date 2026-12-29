# 01-WORKSPACE.min — src: specs/01-WORKSPACE-TREE-AND-PANES.md
PKGS:internal/domain/workspace,internal/workspace,internal/workspace/companion,frontend/src/stores/workspace

## DISK (§1)
<root>/project.luz.json(normative)|.luz-workspace.json(UI session,git-ignorable)|.luz-workspace.old.json(D-52)|nodes/<ulid>.ast.json|assets/|preambles/|exports/
VALID_PROJECT:manifest + >=1 content node file
I-WS-01:CreateProject writes manifest+first content node;block delete of last content node
I-WS-02:no window/tab/split state in manifest
I-WS-03:filename=<node.id>.ast.json;rename=title only

## MANIFEST (§2,§5) JSON camelCase
ProjectManifest{schemaVersion:"1.0.0",projectId:ULID,title,subtitle?,authors:[{name,role}],defaultLanguage:"pt-BR",engineConfig:{defaultEngine:"lualatex",preambleOptions:{},customPreambleFile:null|string},tree:[NodeItem],compositions:[BuildComposition],exportProfiles:[ExportProfile],pluginData?}
NodeItem{id,title,slug,role?,hasContent,excludeFromDefaultBuild,pluginData?,children:[NodeItem]}
NODE_SEM:hasContent=true=>file nodes/<id>.ast.json exists;false=>logical group;content AND children allowed together;depth arbitrary
BuildComposition{id,name,mode,selection:{strategy,nodeIds:[],respectExcludeFlag}}
PluginDataMap=map[string]map[string]any
GO:
```go
type ProjectManifest struct{SchemaVersion string `json:"schemaVersion"`;ProjectID string `json:"projectId"`;Title string `json:"title"`;Subtitle string `json:"subtitle,omitempty"`;Authors []Author `json:"authors"`;DefaultLanguage string `json:"defaultLanguage"`;EngineConfig EngineConfiguration `json:"engineConfig"`;Tree []NodeItem `json:"tree"`;Compositions []BuildComposition `json:"compositions"`;ExportProfiles []ExportProfile `json:"exportProfiles"`;PluginData PluginDataMap `json:"pluginData,omitempty"`}
type NodeItem struct{ID string `json:"id"`;Title string `json:"title"`;Slug string `json:"slug"`;Role string `json:"role,omitempty"`;HasContent bool `json:"hasContent"`;ExcludeFromDefaultBuild bool `json:"excludeFromDefaultBuild"`;PluginData PluginDataMap `json:"pluginData,omitempty"`;Children []NodeItem `json:"children"`}
type BuildComposition struct{ID,Name,Mode string /*json:id,name,mode*/;Selection CompositionSelection `json:"selection"`}
type CompositionSelection struct{Strategy string `json:"strategy"`;NodeIDs []string `json:"nodeIds"`;RespectExcludeFlag bool `json:"respectExcludeFlag"`}
type PluginDataMap map[string]map[string]any
```
EngineConfiguration{defaultEngine string,preambleOptions map[string]any,customPreambleFile *string}(D-06 derived)
Author{name,role}

## COMPOSITIONS (§3)
MODE:"merged"=>DFS concat all selected into ONE master doc|"split_per_node"(D-01 canonical;spec JSON says split_per_root_selection)=>each root in selection.nodeIds compiled with full subtree as independent artifact
STRATEGY:"all"=>DFS whole tree;skip excludeFromDefaultBuild=true subtrees when respectExcludeFlag|"explicit"=>exactly nodeIds (recursive children) in declared array order
DFS_ORDER:pre-order(parent content before children),children array order

## LAYOUT L1 (§4.1) TS
```ts
type LayoutNode=SplitPaneNode|TabGroupNode
interface SplitPaneNode{type:'split';id:string;direction:'horizontal'|'vertical'/*horizontal=side-by-side*/;sizes:[number,number]/*sum 100*/;first:LayoutNode;second:LayoutNode}
interface TabGroupNode{type:'tabGroup';id:string;tabs:WorkspaceTab[];activeTabId:string|null;syncGroupId:string|null}
interface WorkspaceTab{id:string;kind:'node-editor'|'preamble-form'|'export-profiles'|'plugin-panel';targetId:string;title:string;pinned:boolean} // kind is a closed set:Go rejects any other,the frontend drops such tabs(D-49)
```
OPS:Split(tabGroup,dir,move|duplicate tab);MaximizePane(100% area,toggle restore,keyboard cycle);syncGroupId=>anchor navigation sync across panes(e.g. cap-01:v-12)

## LAYOUT L2 COMPANION (§4.2)
Pop-out=>Go starts on-demand HTTP+WS on 127.0.0.1:<dynamic port>;auth header/param X-Luz-Session-Token(ephemeral)
Companion loads same Vue app ?companion=true&windowId=<id>
All AST/prop/selection mutations routed via Go central state;propagated WS+Wails events;target<16ms;no disk write conflicts
Persist open companion windows+tabs+relative geometry in .luz-workspace.json;a companion window changes only its own companionWindows entry(D-51)
WorkspaceSessionState(D-06 derived Go mirror){schemaVersion,layout:LayoutNode(json discriminated by type),companionWindows:[{windowId,layout,geometry{x,y,width,height,monitorHint?}}],activeNodeId?,theme?:"light"|"dark"(absent=>follow the system)}
