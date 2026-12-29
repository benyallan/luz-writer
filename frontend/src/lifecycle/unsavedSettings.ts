// Project settings with changes that are not saved, asked about before quitting (LW-285). Unlike
// text they are never saved on their own: the author saves or reverts them.
import { watch } from 'vue'
import { useCompositionsStore } from '../stores/compositions'
import { useEngineConfigStore } from '../stores/engineConfig'
import { useExportProfilesStore } from '../stores/exportProfiles'
import type { UnsavedText } from './closeGuard'

function drafts() {
  return [
    { nodeId: 'compositions', title: 'Compositions', store: useCompositionsStore(), place: 'the Export profiles tab' },
    { nodeId: 'export-profiles', title: 'Export profiles', store: useExportProfilesStore(), place: 'the Export profiles tab' },
    { nodeId: 'typesetting-defaults', title: 'Typesetting defaults', store: useEngineConfigStore(), place: 'the Settings' },
  ]
}

/** Resolves when no settings save is running, so that settings just saved are not asked about. */
export function settingsSaved(): Promise<void> {
  const saving = () => drafts().some((d) => d.store.saving)
  return new Promise((resolve) => {
    if (!saving()) return resolve()
    watch(saving, () => resolve(), { flush: 'sync', once: true })
  })
}

export function unsavedSettings(): UnsavedText[] {
  return drafts().filter((d) => d.store.dirty).map(({ nodeId, title, place }) => ({
    nodeId,
    title,
    reason: `there are changes to save or revert in ${place}`,
  }))
}
