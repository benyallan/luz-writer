// The views of the tab kinds, for the main window and the companion windows.
import NodeEditorTab from '../editor/NodeEditorTab.vue'
import ExportProfilesManager from '../export/ExportProfilesManager.vue'
import PreambleFormTab from '../export/PreambleFormTab.vue'
import { registerTabKind } from './tabRegistry'

export function registerTabKinds(): void {
  registerTabKind('node-editor', NodeEditorTab)
  registerTabKind('export-profiles', ExportProfilesManager)
  registerTabKind('preamble-form', PreambleFormTab)
}
