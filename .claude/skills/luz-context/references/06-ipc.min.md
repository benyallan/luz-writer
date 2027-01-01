# 06-IPC.min — src: specs/06-WAILS-IPC-CONTRACTS.md
PKGS:internal/bridge,internal/events,frontend/wailsjs/go/bridge(generated)
BOUNDARY(I-01):Vue never touches FS/env/binaries;exactly 5 Go services bound in wails.Run;all public methods take/return JSON DTOs=>Wails generates strict TS bindings

## BridgeError (§2)
```go
type ErrorCode string
const(ErrProjectNotOpen="ERR_PROJECT_NOT_OPEN";ErrLastNodeProtected="ERR_LAST_NODE_PROTECTED";ErrPathTraversal="ERR_PATH_TRAVERSAL";ErrCyclicDependency="ERR_CYCLIC_DEPENDENCY";ErrPreFlightFailed="ERR_PREFLIGHT_FAILED";ErrEngineNotFound="ERR_ENGINE_NOT_FOUND";ErrPluginSignature="ERR_PLUGIN_SIGNATURE";ErrLicenseRequired="ERR_LICENSE_REQUIRED";ErrPermissionDenied="ERR_PERMISSION_DENIED";ErrValidationFailed="ERR_VALIDATION_FAILED";ErrRevisionConflict="ERR_REVISION_CONFLICT"/*D-44*/;ErrInternal="ERR_INTERNAL")
type BridgeError struct{Code ErrorCode `json:"code"`;Message string `json:"message"`;Details any `json:"details,omitempty"`}
func(e *BridgeError)Error()string{return string(e.Code)+": "+e.Message}
```
ALL bridge errors are *BridgeError(JSON-serialised message);domain sentinel errors mapped by errors.Is;unmapped/unexpected errors=>ERR_INTERNAL(G-07 closed);never leak absolute paths/stack traces in message

## SERVICES (§3)
ProjectBridge:
 CreateProject(dirPath,title,defaultLang)(*workspace.ProjectManifest,error)
 OpenProject(dirPath)(*ProjectManifest,error)|CloseProject()error|GetActiveProject()(*ProjectManifest,error)
 CreateProjectInteractive(title,defaultLang)(*ProjectManifest|nil,error)|OpenProjectInteractive()(*ProjectManifest|nil,error) // D-40:Go shows the native folder dialog,then as CreateProject/OpenProject;nil=user cancelled(no change,no event);the path never reaches Vue(I-01);UI uses these,dirPath methods stay for Core/tests
 CreateNode(CreateNodeRequest{parentId(""=root),title,role,hasContent})(*NodeItem,error)
 RenameNode(nodeID,newTitle)error|MoveNode(nodeID,newParentID,targetIndex)error
 UpdateNodeMetadata(nodeID,role,excludeFromDefaultBuild,pluginData)error
 DeleteNode(nodeID)error // ERR_LAST_NODE_PROTECTED if only 1 content node remains
 SaveCompositions([]BuildComposition)error
 LoadWorkspaceSession()(*WorkspaceSessionState,error)|SaveWorkspaceSession(projectID,WorkspaceSessionState)error // D-52:ERR_PROJECT_NOT_OPEN when projectID is not the open project
DocumentBridge:
 LoadNodeDocument(nodeID)(*LoadedNodeDocument{document:ast.NodeDocument,revision:uint64},error)
 SaveNodeDocument(doc ast.NodeDocument,baseRevision int64,originWindowID string)(uint64 newRevision,error) // D-44:baseRevision=revision the edit started from;stale=>ERR_REVISION_CONFLICT details{currentRevision},file untouched;-1=no check(the stored file is corrupt;NOT for "keep mine",which sends the revision known at the click,LW-272)
 ListAllAnchors()([]AnchorSummary{nodeId,nodeTitle,anchorId,previewText,role},error)
 ResolveCrossRef(targetNodeID,targetAnchorID)(*CrossRefTarget{exists,nodeId,nodeTitle,anchorId,snippet},error)
 SearchWorkspace(search.WorkspaceSearchQuery)([]search.SearchMatch,error)
 ResolveAnnotationProposal(nodeID,proposalID,accept bool,originWindowID string)(*LoadedNodeDocument,error) // D-44
TypographyBridge:
 ListEngines()([]engines.EngineStatus,error)|GetPreambleCatalog()([]solver.PreambleOption,error)
 RefreshEngines()([]engines.EngineStatus,error) // D-46:probes again ignoring the cache,e.g. after TeX was installed
 SolvePreamble(engineID,userValues map[string]any)(*solver.SolveResult,error)
 SaveEngineConfig(workspace.EngineConfiguration)error // D-39:validates(engine id known,option values via solver,customPreambleFile via SafeJoin+.tex),atomic manifest write,emits project:manifest-updated
ExportBridge:
 SaveExportProfiles([]exporter.ExportProfile)error|ClonePluginExportPreset(presetID)(*ExportProfile,error)
 RunPreFlight(profileID)([]preflight.PreFlightDiagnostic,error)|RunPreFlightAllEnabled()(map[string][]PreFlightDiagnostic,error)
 RunBatchExport(profileIDs []string)(batchId string,error)|CancelActiveBatchExport()error // D-45:returns at once,results come as export:* events with buildId=batchId;a batch already running=>ERR_VALIDATION_FAILED details{activeBatchId};a cancelled profile gets export:failed ERR_INTERNAL details{cancelled:true}
 RevealExport(outputPath string)error // D-45:outputPath as in export:completed;SafeJoin(outside=>ERR_PATH_TRAVERSAL),missing=>ERR_VALIDATION_FAILED;shows it in the OS file manager,never opens or runs the file
PluginAndWindowBridge:
 ListInstalledPlugins()([]plugins.InstalledPluginInfo,error)|InstallLocalPlugin(packagePath)(*InstalledPluginInfo,error)|InstallLocalPluginInteractive()(*InstalledPluginInfo,error) // D-54:native file dialog in Go,the path never reaches the frontend;cancel=>nil,nil
 SetPluginEnabled(pluginID,enabled,approved []PluginPermission)error/*D-54:approved=what the author was shown and agreed to now;a declared permission neither in it nor approved before=>ERR_PERMISSION_DENIED details{permissions};paid without valid license=>ERR_LICENSE_REQUIRED*/|UninstallPlugin(pluginID)error
 SearchMarketplace(query,page)(*marketplace.CatalogPage,error)|InstallFromMarketplace(pluginID,version)(*InstalledPluginInfo,error)
 ActivatePluginLicense(pluginID,licenseToken)(*plugins.EntitlementStatus,error)
 GetInspectorSchema()([]ast.PropertyDescriptor,error) // core+active plugins
 OpenCompanionWindow(tab workspace.WorkspaceTab)(*CompanionWindowInfo{windowId,url:"http://127.0.0.1:<port>/?companion=true&windowId=..&token=.."},error)|CloseCompanionWindow(windowID)error // D-51:first asks the page to save its pending edits(max 2s);edits it cannot save=>ERR_VALIDATION_FAILED with a message for the author and the window stays open;a page that is disconnected or silent for those 2s is closed anyway

## EVENTHUB (§4) internal/events
hub.Publish(topic,payload)=>runtime.EventsEmit(ctx,topic,Envelope) AND the same Envelope as JSON over WS to all authenticated companion windows(D-41)
ENVELOPE:{topic,originWindowId(omitted when empty),seq(uint64,assigned by the hub per Publish,strictly increasing,one counter for all topics),payload(the topic's payload below)};frontend transport unwraps it;emitters receive envelopes in seq order;app:before-close is a lifecycle event,not a hub topic,and carries no envelope
LIFECYCLE(Wails runtime events of the main window,not hub topics,no data):app:before-close(Go=>window:save pending edits,let a running settings save end,then answer;Go holds every close until the answer and quits anyway after closeGrace 5s without one);app:close-ready(window=>Go:quit now;nothing unsaved,or the author chose Quit without saving);app:close-held(window=>Go:text could not be saved or project settings have unsaved changes,the author is asked,stay open and show the window;the next close asks again;after SIGTERM/Ctrl+C Go quits instead,as nobody may be there to answer);app:close-guard-ready(window=>Go,once its guard listens;until then OnBeforeClose lets a close through at once);app:close-guard-query(Go=>window,once Go listens for close-guard-ready:the guard emits it again,as Wails drops an event nobody listens for)(LW-204,LW-214,LW-225,LW-278,LW-280,LW-289)
ECHO:UI-originated mutations carry originWindowID;emitter ignores own echo
TOPICS:
project:manifest-updated=>ProjectManifest(tree,compositions,profiles,engine changes)
document:updated=>{nodeId,originWindowId,revision}(after atomic write of node file)
preflight:diagnostics=>{profileId,diagnostics[]}
export:started|export:preflight(D-07 from spec04)
export:progress=>{buildId,profileId,stage,pass,totalPasses}
export:completed=>BuildCompletedEvent
export:failed=>{buildId,profileId,error:BridgeError}
export:batch-finished=>{buildId,cancelled} // D-45:exactly once per started batch,after the last event of every profile,when a new batch may start
plugin:proposal-added=>{nodeId,proposal:AnnotationProposal}
companion:closed=>{windowId} // D-51:the window was closed,or its page has been gone for 10s,or never connected within 2min(LW-332),or its address was used twice within 30s(LW-348)

## CONCURRENCY (§5)
NodeLockRegistry:map[nodeID]*sync.RWMutex(guarded);ExportBridge reads+SearchEngine indexing=RLock;SaveNodeDocument=Lock(that node)
AtomicWriteFile:<file>.tmp.<ulid>=>Sync()=>os.Rename();applies to project.luz.json,.luz-workspace.json,nodes/<ulid>.ast.json
