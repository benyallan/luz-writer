export namespace ast {
	
	export class Annotation {
	    id: string;
	    layer: string;
	    anchorId: string;
	    authorType: string;
	    authorId: string;
	    kind: string;
	    body: string;
	    resolved: boolean;
	    pluginData: Record<string, any>;
	    originalText?: string;
	    proposedText?: string;
	    rationale?: string;
	    status?: string;
	
	    static createFrom(source: any = {}) {
	        return new Annotation(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.layer = source["layer"];
	        this.anchorId = source["anchorId"];
	        this.authorType = source["authorType"];
	        this.authorId = source["authorId"];
	        this.kind = source["kind"];
	        this.body = source["body"];
	        this.resolved = source["resolved"];
	        this.pluginData = source["pluginData"];
	        this.originalText = source["originalText"];
	        this.proposedText = source["proposedText"];
	        this.rationale = source["rationale"];
	        this.status = source["status"];
	    }
	}
	export class Mark {
	    type: string;
	    attrs?: Record<string, any>;
	
	    static createFrom(source: any = {}) {
	        return new Mark(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.type = source["type"];
	        this.attrs = source["attrs"];
	    }
	}
	export class Node {
	    type: string;
	    attrs?: Record<string, any>;
	    content?: Node[];
	    marks?: Mark[];
	    text?: string;
	
	    static createFrom(source: any = {}) {
	        return new Node(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.type = source["type"];
	        this.attrs = source["attrs"];
	        this.content = this.convertValues(source["content"], Node);
	        this.marks = this.convertValues(source["marks"], Mark);
	        this.text = source["text"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class NodeDocument {
	    schemaVersion: string;
	    nodeId: string;
	    doc: Node;
	    annotations: Annotation[];
	    pluginData: Record<string, any>;
	
	    static createFrom(source: any = {}) {
	        return new NodeDocument(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.schemaVersion = source["schemaVersion"];
	        this.nodeId = source["nodeId"];
	        this.doc = this.convertValues(source["doc"], Node);
	        this.annotations = this.convertValues(source["annotations"], Annotation);
	        this.pluginData = source["pluginData"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class VisibleWhen {
	    key: string;
	    equals: any;
	
	    static createFrom(source: any = {}) {
	        return new VisibleWhen(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.key = source["key"];
	        this.equals = source["equals"];
	    }
	}
	export class PropertyOption {
	    value: string;
	    label: string;
	
	    static createFrom(source: any = {}) {
	        return new PropertyOption(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.value = source["value"];
	        this.label = source["label"];
	    }
	}
	export class PropertyDescriptor {
	    key: string;
	    namespace: string;
	    target: string;
	    group: string;
	    label: string;
	    description?: string;
	    control: string;
	    defaultValue: any;
	    options?: PropertyOption[];
	    visibleWhen?: VisibleWhen;
	
	    static createFrom(source: any = {}) {
	        return new PropertyDescriptor(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.key = source["key"];
	        this.namespace = source["namespace"];
	        this.target = source["target"];
	        this.group = source["group"];
	        this.label = source["label"];
	        this.description = source["description"];
	        this.control = source["control"];
	        this.defaultValue = source["defaultValue"];
	        this.options = this.convertValues(source["options"], PropertyOption);
	        this.visibleWhen = this.convertValues(source["visibleWhen"], VisibleWhen);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	

}

export namespace bridge {
	
	export class CompanionWindowInfo {
	    windowId: string;
	    url: string;
	
	    static createFrom(source: any = {}) {
	        return new CompanionWindowInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.windowId = source["windowId"];
	        this.url = source["url"];
	    }
	}
	export class LoadedNodeDocument {
	    document: ast.NodeDocument;
	    revision: number;
	
	    static createFrom(source: any = {}) {
	        return new LoadedNodeDocument(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.document = this.convertValues(source["document"], ast.NodeDocument);
	        this.revision = source["revision"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace engines {
	
	export class EngineStatus {
	    engineId: string;
	    displayName: string;
	    isDefault: boolean;
	    available: boolean;
	    binaryPath?: string;
	    version?: string;
	    capabilities: string[];
	
	    static createFrom(source: any = {}) {
	        return new EngineStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.engineId = source["engineId"];
	        this.displayName = source["displayName"];
	        this.isDefault = source["isDefault"];
	        this.available = source["available"];
	        this.binaryPath = source["binaryPath"];
	        this.version = source["version"];
	        this.capabilities = source["capabilities"];
	    }
	}

}

export namespace marketplace {
	
	export class CatalogEntry {
	    id: string;
	    name: string;
	    description: string;
	    publisher: string;
	    latestVersion: string;
	    pricingModel: string;
	
	    static createFrom(source: any = {}) {
	        return new CatalogEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.description = source["description"];
	        this.publisher = source["publisher"];
	        this.latestVersion = source["latestVersion"];
	        this.pricingModel = source["pricingModel"];
	    }
	}
	export class CatalogPage {
	    items: CatalogEntry[];
	    page: number;
	    hasMore: boolean;
	
	    static createFrom(source: any = {}) {
	        return new CatalogPage(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.items = this.convertValues(source["items"], CatalogEntry);
	        this.page = source["page"];
	        this.hasMore = source["hasMore"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace plugins {
	
	export class EntitlementStatus {
	    pluginId: string;
	    licensed: boolean;
	    // Go type: time
	    lastValidatedAt: any;
	    // Go type: time
	    graceEndsAt: any;
	    reason?: string;
	
	    static createFrom(source: any = {}) {
	        return new EntitlementStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.pluginId = source["pluginId"];
	        this.licensed = source["licensed"];
	        this.lastValidatedAt = this.convertValues(source["lastValidatedAt"], null);
	        this.graceEndsAt = this.convertValues(source["graceEndsAt"], null);
	        this.reason = source["reason"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class InstalledPluginInfo {
	    id: string;
	    name: string;
	    version: string;
	    publisher: string;
	    enabled: boolean;
	    permissions: string[];
	    approvedPermissions: string[];
	    source: string;
	
	    static createFrom(source: any = {}) {
	        return new InstalledPluginInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.version = source["version"];
	        this.publisher = source["publisher"];
	        this.enabled = source["enabled"];
	        this.permissions = source["permissions"];
	        this.approvedPermissions = source["approvedPermissions"];
	        this.source = source["source"];
	    }
	}

}

export namespace preflight {
	
	export class PreFlightDiagnostic {
	    ruleCode: string;
	    severity: string;
	    filePath: string;
	    line?: number;
	    column?: number;
	    message: string;
	    suggestion?: string;
	    anchorId?: string;
	
	    static createFrom(source: any = {}) {
	        return new PreFlightDiagnostic(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ruleCode = source["ruleCode"];
	        this.severity = source["severity"];
	        this.filePath = source["filePath"];
	        this.line = source["line"];
	        this.column = source["column"];
	        this.message = source["message"];
	        this.suggestion = source["suggestion"];
	        this.anchorId = source["anchorId"];
	    }
	}

}

export namespace solver {
	
	export class OptionChoice {
	    value: string;
	    label: string;
	
	    static createFrom(source: any = {}) {
	        return new OptionChoice(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.value = source["value"];
	        this.label = source["label"];
	    }
	}
	export class OptionState {
	    id: string;
	    active: boolean;
	    value: any;
	    disabledByEngine: boolean;
	    disabledReason?: string;
	    autoActivatedBy?: string;
	
	    static createFrom(source: any = {}) {
	        return new OptionState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.active = source["active"];
	        this.value = source["value"];
	        this.disabledByEngine = source["disabledByEngine"];
	        this.disabledReason = source["disabledReason"];
	        this.autoActivatedBy = source["autoActivatedBy"];
	    }
	}
	export class PreambleOption {
	    id: string;
	    namespace: string;
	    category: string;
	    label: string;
	    description?: string;
	    control: string;
	    defaultValue: any;
	    choices?: OptionChoice[];
	    hidden?: boolean;
	    requiredCapabilities?: string[];
	    excludedEngines?: string[];
	    engineNotes?: Record<string, string>;
	    weight: number;
	    requires?: string[];
	    conflictsWith?: string[];
	    before?: string[];
	    after?: string[];
	    emitByEngine: Record<string, string>;
	
	    static createFrom(source: any = {}) {
	        return new PreambleOption(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.namespace = source["namespace"];
	        this.category = source["category"];
	        this.label = source["label"];
	        this.description = source["description"];
	        this.control = source["control"];
	        this.defaultValue = source["defaultValue"];
	        this.choices = this.convertValues(source["choices"], OptionChoice);
	        this.hidden = source["hidden"];
	        this.requiredCapabilities = source["requiredCapabilities"];
	        this.excludedEngines = source["excludedEngines"];
	        this.engineNotes = source["engineNotes"];
	        this.weight = source["weight"];
	        this.requires = source["requires"];
	        this.conflictsWith = source["conflictsWith"];
	        this.before = source["before"];
	        this.after = source["after"];
	        this.emitByEngine = source["emitByEngine"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class ValidationIssue {
	    severity: string;
	    code: string;
	    message: string;
	    optionA?: string;
	    optionB?: string;
	
	    static createFrom(source: any = {}) {
	        return new ValidationIssue(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.severity = source["severity"];
	        this.code = source["code"];
	        this.message = source["message"];
	        this.optionA = source["optionA"];
	        this.optionB = source["optionB"];
	    }
	}
	export class SolveResult {
	    engineId: string;
	    options: OptionState[];
	    issues: ValidationIssue[];
	    orderedIds: string[];
	    preambleTex: string;
	
	    static createFrom(source: any = {}) {
	        return new SolveResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.engineId = source["engineId"];
	        this.options = this.convertValues(source["options"], OptionState);
	        this.issues = this.convertValues(source["issues"], ValidationIssue);
	        this.orderedIds = source["orderedIds"];
	        this.preambleTex = source["preambleTex"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

export namespace workspace {
	
	export class AnchorSummary {
	    nodeId: string;
	    nodeTitle: string;
	    anchorId: string;
	    previewText: string;
	    role: string;
	
	    static createFrom(source: any = {}) {
	        return new AnchorSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.nodeId = source["nodeId"];
	        this.nodeTitle = source["nodeTitle"];
	        this.anchorId = source["anchorId"];
	        this.previewText = source["previewText"];
	        this.role = source["role"];
	    }
	}
	export class Author {
	    name: string;
	    role: string;
	
	    static createFrom(source: any = {}) {
	        return new Author(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.role = source["role"];
	    }
	}
	export class CompositionSelection {
	    strategy: string;
	    nodeIds: string[];
	    respectExcludeFlag: boolean;
	
	    static createFrom(source: any = {}) {
	        return new CompositionSelection(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.strategy = source["strategy"];
	        this.nodeIds = source["nodeIds"];
	        this.respectExcludeFlag = source["respectExcludeFlag"];
	    }
	}
	export class BuildComposition {
	    id: string;
	    name: string;
	    mode: string;
	    selection: CompositionSelection;
	
	    static createFrom(source: any = {}) {
	        return new BuildComposition(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.mode = source["mode"];
	        this.selection = this.convertValues(source["selection"], CompositionSelection);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class WindowGeometry {
	    x: number;
	    y: number;
	    width: number;
	    height: number;
	    monitorHint?: string;
	
	    static createFrom(source: any = {}) {
	        return new WindowGeometry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.x = source["x"];
	        this.y = source["y"];
	        this.width = source["width"];
	        this.height = source["height"];
	        this.monitorHint = source["monitorHint"];
	    }
	}
	export class WorkspaceTab {
	    id: string;
	    kind: string;
	    targetId: string;
	    title: string;
	    pinned: boolean;
	
	    static createFrom(source: any = {}) {
	        return new WorkspaceTab(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.kind = source["kind"];
	        this.targetId = source["targetId"];
	        this.title = source["title"];
	        this.pinned = source["pinned"];
	    }
	}
	export class LayoutNode {
	    type: string;
	    id: string;
	    direction?: string;
	    sizes?: number[];
	    first?: LayoutNode;
	    second?: LayoutNode;
	    tabs?: WorkspaceTab[];
	    activeTabId?: string;
	    syncGroupId?: string;
	
	    static createFrom(source: any = {}) {
	        return new LayoutNode(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.type = source["type"];
	        this.id = source["id"];
	        this.direction = source["direction"];
	        this.sizes = source["sizes"];
	        this.first = this.convertValues(source["first"], LayoutNode);
	        this.second = this.convertValues(source["second"], LayoutNode);
	        this.tabs = this.convertValues(source["tabs"], WorkspaceTab);
	        this.activeTabId = source["activeTabId"];
	        this.syncGroupId = source["syncGroupId"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class CompanionWindowState {
	    windowId: string;
	    layout: LayoutNode;
	    geometry: WindowGeometry;
	
	    static createFrom(source: any = {}) {
	        return new CompanionWindowState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.windowId = source["windowId"];
	        this.layout = this.convertValues(source["layout"], LayoutNode);
	        this.geometry = this.convertValues(source["geometry"], WindowGeometry);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class CreateNodeRequest {
	    parentId: string;
	    title: string;
	    role: string;
	    hasContent: boolean;
	
	    static createFrom(source: any = {}) {
	        return new CreateNodeRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.parentId = source["parentId"];
	        this.title = source["title"];
	        this.role = source["role"];
	        this.hasContent = source["hasContent"];
	    }
	}
	export class CrossRefTarget {
	    exists: boolean;
	    nodeId: string;
	    nodeTitle: string;
	    anchorId: string;
	    snippet: string;
	
	    static createFrom(source: any = {}) {
	        return new CrossRefTarget(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.exists = source["exists"];
	        this.nodeId = source["nodeId"];
	        this.nodeTitle = source["nodeTitle"];
	        this.anchorId = source["anchorId"];
	        this.snippet = source["snippet"];
	    }
	}
	export class EngineConfiguration {
	    defaultEngine: string;
	    preambleOptions: Record<string, any>;
	    customPreambleFile?: string;
	
	    static createFrom(source: any = {}) {
	        return new EngineConfiguration(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.defaultEngine = source["defaultEngine"];
	        this.preambleOptions = source["preambleOptions"];
	        this.customPreambleFile = source["customPreambleFile"];
	    }
	}
	export class PageGeometry {
	    trimWidthMm: number;
	    trimHeightMm: number;
	    bleedMm: number;
	    marginTopMm: number;
	    marginBottomMm: number;
	    marginInnerMm: number;
	    marginOuterMm: number;
	    mirrorMargins: boolean;
	
	    static createFrom(source: any = {}) {
	        return new PageGeometry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.trimWidthMm = source["trimWidthMm"];
	        this.trimHeightMm = source["trimHeightMm"];
	        this.bleedMm = source["bleedMm"];
	        this.marginTopMm = source["marginTopMm"];
	        this.marginBottomMm = source["marginBottomMm"];
	        this.marginInnerMm = source["marginInnerMm"];
	        this.marginOuterMm = source["marginOuterMm"];
	        this.mirrorMargins = source["mirrorMargins"];
	    }
	}
	export class ExportProfile {
	    id: string;
	    name: string;
	    slug: string;
	    enabledInBatch: boolean;
	    compositionId: string;
	    targetFormat: string;
	    outputPattern: string;
	    engineId: string;
	    preambleSource: string;
	    customPreamblePath?: string;
	    sourcePresetId?: string;
	    pageGeometry: PageGeometry;
	    preambleValues?: Record<string, any>;
	    annotationLayers?: Record<string, string>;
	    pluginData?: Record<string, any>;
	
	    static createFrom(source: any = {}) {
	        return new ExportProfile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.slug = source["slug"];
	        this.enabledInBatch = source["enabledInBatch"];
	        this.compositionId = source["compositionId"];
	        this.targetFormat = source["targetFormat"];
	        this.outputPattern = source["outputPattern"];
	        this.engineId = source["engineId"];
	        this.preambleSource = source["preambleSource"];
	        this.customPreamblePath = source["customPreamblePath"];
	        this.sourcePresetId = source["sourcePresetId"];
	        this.pageGeometry = this.convertValues(source["pageGeometry"], PageGeometry);
	        this.preambleValues = source["preambleValues"];
	        this.annotationLayers = source["annotationLayers"];
	        this.pluginData = source["pluginData"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class NodeItem {
	    id: string;
	    title: string;
	    slug: string;
	    role?: string;
	    hasContent: boolean;
	    excludeFromDefaultBuild: boolean;
	    pluginData?: Record<string, any>;
	    children: NodeItem[];
	
	    static createFrom(source: any = {}) {
	        return new NodeItem(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.title = source["title"];
	        this.slug = source["slug"];
	        this.role = source["role"];
	        this.hasContent = source["hasContent"];
	        this.excludeFromDefaultBuild = source["excludeFromDefaultBuild"];
	        this.pluginData = source["pluginData"];
	        this.children = this.convertValues(source["children"], NodeItem);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class ProjectManifest {
	    schemaVersion: string;
	    projectId: string;
	    title: string;
	    subtitle?: string;
	    authors: Author[];
	    defaultLanguage: string;
	    engineConfig: EngineConfiguration;
	    tree: NodeItem[];
	    compositions: BuildComposition[];
	    exportProfiles: ExportProfile[];
	    pluginData?: Record<string, any>;
	
	    static createFrom(source: any = {}) {
	        return new ProjectManifest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.schemaVersion = source["schemaVersion"];
	        this.projectId = source["projectId"];
	        this.title = source["title"];
	        this.subtitle = source["subtitle"];
	        this.authors = this.convertValues(source["authors"], Author);
	        this.defaultLanguage = source["defaultLanguage"];
	        this.engineConfig = this.convertValues(source["engineConfig"], EngineConfiguration);
	        this.tree = this.convertValues(source["tree"], NodeItem);
	        this.compositions = this.convertValues(source["compositions"], BuildComposition);
	        this.exportProfiles = this.convertValues(source["exportProfiles"], ExportProfile);
	        this.pluginData = source["pluginData"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class WorkspaceSessionState {
	    schemaVersion: string;
	    layout: LayoutNode;
	    companionWindows: CompanionWindowState[];
	    activeNodeId?: string;
	    theme?: string;
	
	    static createFrom(source: any = {}) {
	        return new WorkspaceSessionState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.schemaVersion = source["schemaVersion"];
	        this.layout = this.convertValues(source["layout"], LayoutNode);
	        this.companionWindows = this.convertValues(source["companionWindows"], CompanionWindowState);
	        this.activeNodeId = source["activeNodeId"];
	        this.theme = source["theme"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

