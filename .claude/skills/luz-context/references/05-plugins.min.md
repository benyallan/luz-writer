# 05-PLUGINS.min — src: specs/05-PLUGIN-SDK-AND-EXTENSION-POINTS.md (+ specs/00 §4)
PKGS:internal/plugins,internal/plugins/sandbox,internal/plugins/marketplace,frontend/src/plugins
SCOPE_V1:Core ships NO genre/ABNT/bible/cover/advanced-search/AI logic;only typed EPs

## PACKAGE .luzplugin (§2.1) = ZIP
<id>-<version>.luzplugin:plugin.json|signature.sig(Ed25519 over SHA-256 of manifest+artifacts)|dist/backend.js(goja,opt)|dist/panel.html(iframe,opt)|assets/
VERIFY:reject if Ed25519 sig != publisher public key OR SHA-256 mismatch=>ERR_PLUGIN_SIGNATURE;zip-slip safe extraction
SIGNING FORMAT(D-35):signature.sig=64 raw bytes Ed25519 over SHA-256(L);L="plugin.json\0<sha256hex>\n" then one "path\0<sha256hex>\n" per other regular file(excluding signature.sig),sorted bytewise,lowercase hex,dirs unsigned;key fingerprint="sha256:"+hex(SHA-256(32-byte raw key)) must equal manifest fingerprint;limits total 50 MiB,entry 20 MiB,2048 entries,path 240 bytes,file 64 MiB;strict zip(store|deflate,no zip64/multi-disk/encryption/comment/extra data);names [A-Za-z0-9._-] segments,unique ignoring ASCII case,regular files+dirs only

## plugin.json (§2.2)
{schemaVersion:"1.0.0",id:reverse-DNS,name,version:semver,description,publisher:{id,name,publicKeyFingerprint:"sha256:.."},pricing:{model:"free"|"paid"|"freemium",sku?,offlineGraceDays:30},permissions:[PluginPermission],contributes:{exportPresets:[],structuralRoles:[],propertySchemas:[],preambleOptions:[],panels:[]},entrypoints:{backend?:"dist/backend.js",frontend?:"dist/panel.html"}}

## SOURCES & LICENSES (§2.3,00§4.4)
PluginSourceProvider:local-fs(.luzplugin file)|cloud-marketplace(HTTPS:search,versions,changelog,download signed,update,remove)
EntitlementManager:paid|freemium=>signed license cert(JWT/PASETO,ADR D-09) in local vault;offline grace=offlineGraceDays(default 30) since last online validation;expired=>ERR_LICENSE_REQUIRED

## SANDBOX (§3)
BACKEND:goja VM per plugin,in a process of its own(D-53);NO os,fs,net,process,require;only injected `luz`(PluginContext);methods mounted ONLY if permission approved
FRONTEND:<iframe sandbox="allow-scripts">;no host DOM/localStorage;theme CSS vars --luz-bg,--luz-fg,--luz-accent,--luz-border;typed messages over MessageChannel
PERMISSIONS:
workspace:read=>tree,node AST,props,search index
workspace:annotate=>create/edit annotations+AnnotationProposal
workspace:metadata=>RW own pluginData["<id>"] only
build:postprocess=>subscribe BuildCompletedEvent
fs:export-write=>write derived artifacts ONLY inside <project>/exports/
network:https=>Go-mediated HTTPS client,domains auditable by user
APPROVAL:user approves declared permissions on activation;missing=>ERR_PERMISSION_DENIED

## EXTENSION POINTS (§4)
EP-01 metadata:luz.metadata.get(scope,targetId)/set(scope,targetId,payload);scope="project"|"node"|"annotation";stored at pluginData["<plugin.id>"];unknown/disabled plugin data preserved on save/move
EP-02 exportPresets:presets(trim,margins,bleed,engine,solver values);UI lists presets of ACTIVE plugins;clone to project.luz.json in 1 click(preambleSource="plugin_preset",sourcePresetId)
EP-03 structuralRoles=>new BlockAttrs.role & semanticSpan.role values,valid in a document also when the plugin is off(D-54);propertySchemas=>PropertyDescriptor[] in Inspector writing to block/span pluginData;preambleOptions=>PreambleOption[] into solver catalog,same rules(engines,requires,conflicts,weight)
EP-04 luz.build.onCompleted(cb(event BuildCompletedEvent));needs build:postprocess;cover plugins use pageCount,trimWidthMm,trimHeightMm,bleedMm=>write exports/capa-{profileSlug}.pdf via fs:export-write
EP-05 WorkspaceQueryAPI:Go inverted index over plain text,role,marks,annotations,indexable pluginData keys,all nodes
```ts
interface WorkspaceSearchQuery{scope:'active-node'|'project';nodeIds?:string[];textPattern?:string/*substring or regex*/;roles?:string[];annotationLayers?:string[];limit?:number}
```
 returns SearchMatch{nodeId,snippet(context),astPath/position,role?,marks?,pluginData?}(D-06 derived)
EP-06 AnnotationProposalAPI:plugins NEVER overwrite AST;emit proposal anchored to annotationAnchor
```json
{"id":"ULID","layer":"plugin:<plugin-id>","anchorId":"ULID","authorType":"plugin","authorId":"<plugin-id>","kind":"suggestion","originalText":"..","proposedText":"..","rationale":"..","status":"pending"}
```
 editor shows inline diff/popover;Accept=>apply substitution in AST;Reject=>discard;status pending|accepted|rejected
