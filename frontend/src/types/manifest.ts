// TS mirror of the project manifest (references/01-workspace.min.md §MANIFEST, JSON camelCase).
// Plain data interfaces: values come from JSON (bridge results and hub events), never from the
// generated wailsjs classes' constructors.
import type { workspace } from '../bridge'

/** Namespaced plugin values (Go workspace.PluginDataMap). */
export type PluginDataMap = Record<string, Record<string, unknown>>

export interface Author {
  name: string
  role: string
}

export interface EngineConfiguration {
  defaultEngine: string
  preambleOptions: Record<string, unknown>
  customPreambleFile?: string | null
}

export interface NodeItem {
  id: string
  title: string
  slug: string
  role?: string
  /** true: nodes/<id>.ast.json exists; false: a logical group. Both may have children. */
  hasContent: boolean
  excludeFromDefaultBuild: boolean
  pluginData?: PluginDataMap
  children: NodeItem[]
}

export interface CompositionSelection {
  strategy: string
  nodeIds: string[]
  respectExcludeFlag: boolean
}

export interface BuildComposition {
  id: string
  name: string
  mode: string
  selection: CompositionSelection
}

/** Export profiles are owned by the export panel (LW-099); the manifest only carries them. */
export type ExportProfile = workspace.ExportProfile

export interface ProjectManifest {
  schemaVersion: string
  projectId: string
  title: string
  subtitle?: string
  authors: Author[]
  defaultLanguage: string
  engineConfig: EngineConfiguration
  tree: NodeItem[]
  compositions: BuildComposition[]
  exportProfiles: ExportProfile[]
  pluginData?: PluginDataMap
}

/** Arguments of ProjectBridge.CreateNode (parentId "" = root of the tree). */
export interface CreateNodeRequest {
  parentId: string
  title: string
  role: string
  hasContent: boolean
}

/** Narrows a hub payload or bridge result to a manifest (shape check of the identifying fields). */
export function isProjectManifest(v: unknown): v is ProjectManifest {
  if (typeof v !== 'object' || v === null) return false
  const m = v as { projectId?: unknown; title?: unknown; tree?: unknown }
  return typeof m.projectId === 'string' && typeof m.title === 'string' && Array.isArray(m.tree)
}
