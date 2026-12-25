// Draft of the project's typesetting defaults, manifest.engineConfig (LW-206, D-39; a store since
// LW-218). Edits stay here until save(), which sends them with TypographyBridge.SaveEngineConfig.
// Go validates; an ERR_VALIDATION_FAILED lists one {field, message} per problem (fieldProblems).
// While it has no unsaved edits the draft follows project:manifest-updated (through the workspace
// store). Unsaved edits refuse a project switch, as those of the export profiles do.
import { acceptHMRUpdate, defineStore } from 'pinia'
import { computed, ref, shallowRef, watch } from 'vue'
import { TypographyBridge, toBridgeError, type BridgeError, type workspace as models } from '../bridge'
import type { EngineConfiguration } from '../types/manifest'
import { usePreambleStore, type PreambleConfig } from './preamble'
import { useWorkspaceStore } from './workspace'

export interface FieldProblem {
  field: string
  message: string
}

/** engineConfig as the form's PreambleConfig. */
function toForm(c: EngineConfiguration | undefined): PreambleConfig {
  const file = c?.customPreambleFile ?? ''
  return {
    engineId: c?.defaultEngine ?? '',
    preambleSource: file ? 'custom_file' : 'solver',
    customPreamblePath: file,
    preambleValues: { ...(c?.preambleOptions ?? {}) },
  }
}

/** The form's PreambleConfig as engineConfig (a plugin preset has no project-level meaning). */
function toConfig(f: PreambleConfig, shownEngine: string): EngineConfiguration {
  return {
    defaultEngine: f.engineId || shownEngine,
    preambleOptions: { ...f.preambleValues },
    customPreambleFile: f.preambleSource === 'custom_file' ? f.customPreamblePath.trim() : null,
  }
}

export const useEngineConfigStore = defineStore('engineConfig', () => {
  const workspace = useWorkspaceStore()
  const preamble = usePreambleStore()
  // Replaced as a whole on every edit, never changed in place.
  const draft = shallowRef<PreambleConfig>(toForm(undefined))
  const dirty = ref(false)
  const saving = ref(false)
  const error = ref<BridgeError | null>(null)

  function revert(): void {
    draft.value = toForm(workspace.manifest?.engineConfig)
    dirty.value = false
    error.value = null
  }

  watch(() => workspace.manifest?.engineConfig, () => {
    if (!dirty.value) revert()
  }, { immediate: true })

  workspace.onBeforeProjectSwitch(() =>
    dirty.value ? 'Unsaved typesetting defaults: save or revert them before switching project.' : null, 'engineConfig')
  /** Changes with the project, so save() can tell that its error belongs to an earlier one. */
  let project = 0
  workspace.onProjectChange(() => {
    project += 1
    revert()
  }, 'engineConfig')

  /** Why the draft cannot be saved, or null. */
  const problem = computed<string | null>(() =>
    draft.value.preambleSource === 'custom_file' && !draft.value.customPreamblePath.trim() ? 'Choose the preamble file.' : null)
  const canSave = computed(() => dirty.value && !saving.value && problem.value === null)

  /** Field problems of a validation failure, if Go sent them. */
  const fieldProblems = computed<FieldProblem[]>(() => {
    const d = error.value?.details
    if (!Array.isArray(d)) return []
    return d.filter((p): p is FieldProblem =>
      typeof p === 'object' && p !== null && typeof (p as FieldProblem).field === 'string' && typeof (p as FieldProblem).message === 'string')
  })

  function update(next: PreambleConfig): void {
    draft.value = next
    dirty.value = true
  }

  async function save(): Promise<void> {
    if (!canSave.value) return
    saving.value = true
    const sent = draft.value
    const savedProject = project
    try {
      // With no engine chosen the form shows the default one: save what the author sees.
      const cfg = toConfig(sent, preamble.defaultEngineId)
      // Plain JSON DTO; the generated class type only adds a convertValues helper.
      await TypographyBridge.SaveEngineConfig(cfg as unknown as models.EngineConfiguration)
      // Keep the saved draft on screen; project:manifest-updated brings the same config back.
      // An edit made while saving is still unsaved.
      if (draft.value === sent) dirty.value = false
      error.value = null
    } catch (e) {
      if (project === savedProject) error.value = toBridgeError(e)
    } finally {
      saving.value = false
    }
  }

  return { draft, dirty, saving, error, problem, canSave, fieldProblems, update, save, revert }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(useEngineConfigStore, import.meta.hot))
