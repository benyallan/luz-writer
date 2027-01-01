// The single entry point for Go calls and hub events. Components and stores
// import from '@/bridge' (this module) only, never from wailsjs/ or window.go.
//
// Each service object has the generated binding's method names and types, but
// every call goes through the window's Transport, so the same code runs in the
// Wails window and in a companion window.

import type * as ProjectBindings from '../../wailsjs/go/bridge/ProjectBridge'
import type * as DocumentBindings from '../../wailsjs/go/bridge/DocumentBridge'
import type * as TypographyBindings from '../../wailsjs/go/bridge/TypographyBridge'
import type * as ExportBindings from '../../wailsjs/go/bridge/ExportBridge'
import type * as PluginAndWindowBindings from '../../wailsjs/go/bridge/PluginAndWindowBridge'
import type { plugins, solver, workspace } from '../../wailsjs/go/models'
import { getTransport } from './transport'

export type { ast, engines, marketplace, plugins, preflight, solver, workspace } from '../../wailsjs/go/models'
export { ERROR_CODES, isBridgeError, toBridgeError } from './errors'
export type { BridgeError, ErrorCode } from './errors'
export { getTransport, setTransport, windowId, readWindowContext, WailsTransport, CompanionWsTransport } from './transport'
export type { LinkStatus, Transport, WindowContext } from './transport'
export { useLuzEvent, isLuzEnvelope } from './useLuzEvent'
export type { EventTopic, LuzEnvelope } from './useLuzEvent'

/** Go workspace.PluginDataMap (not emitted by the Wails generator): namespace -> values. */
export type PluginDataMap = Record<string, Record<string, unknown>>

export type ProjectBridgeApi = Omit<
  typeof ProjectBindings,
  'UpdateNodeMetadata' | 'CreateProjectInteractive' | 'OpenProjectInteractive'
> & {
  UpdateNodeMetadata(nodeId: string, role: string, excludeFromDefaultBuild: boolean, pluginData: PluginDataMap): Promise<void>
  /** Shows the native folder dialog in Go and creates the project there (D-40). null = cancelled. */
  CreateProjectInteractive(title: string, defaultLang: string): Promise<workspace.ProjectManifest | null>
  /** Shows the native folder dialog in Go and opens the project there (D-40). null = cancelled. */
  OpenProjectInteractive(): Promise<workspace.ProjectManifest | null>
}
export type DocumentBridgeApi = typeof DocumentBindings
export type TypographyBridgeApi = Omit<typeof TypographyBindings, 'SolvePreamble'> & {
  SolvePreamble(engineId: string, userValues: Record<string, unknown>): Promise<solver.SolveResult>
}
export type ExportBridgeApi = typeof ExportBindings
export type PluginAndWindowBridgeApi = Omit<
  typeof PluginAndWindowBindings,
  'InstallLocalPluginInteractive' | 'SetPluginEnabled'
> & {
  /** Shows the native file dialog in Go and installs the chosen package (D-54). null = cancelled. */
  InstallLocalPluginInteractive(): Promise<plugins.InstalledPluginInfo | null>
  /** approved: the permissions that the author was shown and agreed to now (D-54). */
  SetPluginEnabled(pluginId: string, enabled: boolean, approved: string[]): Promise<void>
}

type MethodName<Api> = Extract<keyof Api, string>

function service<Api>(name: string, methods: readonly MethodName<Api>[]): Api {
  const api: Record<string, (...args: unknown[]) => Promise<unknown>> = {}
  for (const m of methods) {
    api[m] = (...args: unknown[]) => getTransport().call(`${name}.${m}`, args)
  }
  return Object.freeze(api) as unknown as Api
}

export const ProjectBridge = service<ProjectBridgeApi>('ProjectBridge', [
  'CreateProject',
  'OpenProject',
  'CreateProjectInteractive',
  'OpenProjectInteractive',
  'CloseProject',
  'GetActiveProject',
  'CreateNode',
  'RenameNode',
  'MoveNode',
  'UpdateNodeMetadata',
  'DeleteNode',
  'SaveCompositions',
  'LoadWorkspaceSession',
  'SaveWorkspaceSession',
])

export const DocumentBridge = service<DocumentBridgeApi>('DocumentBridge', [
  'LoadNodeDocument',
  'SaveNodeDocument',
  'ListAllAnchors',
  'ResolveCrossRef',
  'ResolveAnnotationProposal',
])

export const TypographyBridge = service<TypographyBridgeApi>('TypographyBridge', [
  'ListEngines',
  'RefreshEngines',
  'GetPreambleCatalog',
  'SolvePreamble',
  'SaveEngineConfig',
])

export const ExportBridge = service<ExportBridgeApi>('ExportBridge', [
  'SaveExportProfiles',
  'RunPreFlight',
  'RunPreFlightAllEnabled',
  'RunBatchExport',
  'CancelActiveBatchExport',
  'RevealExport',
])

export const PluginAndWindowBridge = service<PluginAndWindowBridgeApi>('PluginAndWindowBridge', [
  'OpenCompanionWindow',
  'CloseCompanionWindow',
  'GetInspectorSchema',
  'ListInstalledPlugins',
  'InstallLocalPlugin',
  'InstallLocalPluginInteractive',
  'SetPluginEnabled',
  'UninstallPlugin',
  'SearchMarketplace',
  'InstallFromMarketplace',
  'ActivatePluginLicense',
])
export { openInBrowser, wailsAppLifecycle, type AppLifecycle } from './appLifecycle'
