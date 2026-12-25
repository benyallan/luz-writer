// Project settings with changes that are not saved, asked about before quitting (LW-285). Unlike
// text they are never saved on their own: the author saves or reverts them.
import { useCompositionsStore } from '../stores/compositions'
import { useEngineConfigStore } from '../stores/engineConfig'
import { useExportProfilesStore } from '../stores/exportProfiles'
import type { UnsavedText } from './closeGuard'

export function unsavedSettings(): UnsavedText[] {
  const drafts = [
    { nodeId: 'compositions', title: 'Compositions', store: useCompositionsStore() },
    { nodeId: 'export-profiles', title: 'Export profiles', store: useExportProfilesStore() },
    { nodeId: 'typesetting-defaults', title: 'Typesetting defaults', store: useEngineConfigStore() },
  ]
  return drafts.filter((d) => d.store.dirty).map(({ nodeId, title }) => ({
    nodeId,
    title,
    reason: 'there are changes to save or revert in the Export profiles tab',
  }))
}
