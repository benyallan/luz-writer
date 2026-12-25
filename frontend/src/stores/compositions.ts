// Draft of the project's build compositions (LW-098; a store since LW-285). Edits stay here until
// save(), which sends the whole list with ProjectBridge.SaveCompositions; Go validates. So they
// survive leaving the editor's section or closing its tab, and two editors show the same draft.
// While it has no unsaved edits the draft follows project:manifest-updated (through the workspace
// store). Unsaved edits refuse a project switch, as those of the export profiles do.
import { acceptHMRUpdate, defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { ProjectBridge, toBridgeError, type workspace as models } from '../bridge'
import type { BuildComposition } from '../types/manifest'
import { useWorkspaceStore } from './workspace'

export function cloneCompositions(list: readonly BuildComposition[]): BuildComposition[] {
  return list.map((c) => ({
    ...c,
    selection: { ...c.selection, nodeIds: [...(c.selection.nodeIds ?? [])] },
  }))
}

export const useCompositionsStore = defineStore('compositions', () => {
  const workspace = useWorkspaceStore()
  /** Editors change it in place and call touch() after each change. */
  const draft = ref<BuildComposition[]>([])
  const dirty = ref(false)
  const saving = ref(false)
  /** Counts the edits, so save() can tell that the draft changed while it ran (LW-215). */
  let edits = 0

  function touch(): void {
    edits += 1
    dirty.value = true
  }

  function revert(): void {
    draft.value = cloneCompositions(workspace.manifest?.compositions ?? [])
    dirty.value = false
  }

  watch(() => workspace.manifest?.compositions, () => {
    if (!dirty.value) revert()
  }, { immediate: true })

  workspace.onBeforeProjectSwitch(() =>
    dirty.value ? 'Unsaved composition changes: save or revert them before switching project.' : null, 'compositions')
  /** Changes with the project, so save() can tell that its result belongs to an earlier one. */
  let project = 0
  workspace.onProjectChange(() => {
    project += 1
    revert()
  }, 'compositions')

  /** Saves the whole draft; the caller checks it first. True when nothing is left unsaved. */
  async function save(): Promise<boolean> {
    if (!dirty.value || saving.value) return false
    saving.value = true
    const [savedProject, sent] = [project, edits]
    try {
      // Plain JSON DTOs; the generated class type only adds a convertValues helper.
      await ProjectBridge.SaveCompositions(cloneCompositions(draft.value) as unknown as models.BuildComposition[])
      // Keep the saved draft on screen: the manifest-updated event (which may already have come)
      // brings the same list, and resetting now could flash the old one until it arrives.
      // An edit made while the save ran was not sent: the draft stays dirty then.
      if (project !== savedProject || edits !== sent) return false
      dirty.value = false
      return true
    } catch (e) {
      if (project === savedProject) workspace.lastError = toBridgeError(e)
      return false
    } finally {
      saving.value = false
    }
  }

  return { draft, dirty, saving, touch, revert, save }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(useCompositionsStore, import.meta.hot))
