// The Inspector schema (GetInspectorSchema): Core and the active plugins. Loaded once, when
// the first Inspector opens.
import { acceptHMRUpdate, defineStore } from 'pinia'
import { ref, shallowRef } from 'vue'
import { PluginAndWindowBridge, toBridgeError, type BridgeError, type ast } from '../../bridge'

export const useInspectorSchema = defineStore('inspectorSchema', () => {
  const descriptors = shallowRef<readonly ast.PropertyDescriptor[] | null>(null)
  const error = ref<BridgeError | null>(null)
  let latest = 0

  /** Loads the schema again: for when a plugin was enabled, disabled, updated or removed (LW-102). */
  async function refresh(): Promise<void> {
    const call = ++latest
    try {
      const loaded = await PluginAndWindowBridge.GetInspectorSchema()
      if (call !== latest) return
      descriptors.value = loaded
      error.value = null
    } catch (e) {
      if (call === latest) error.value = toBridgeError(e)
    }
  }

  let first: Promise<void> | null = null
  /** Loads the schema unless it is there or on its way. A failed load is tried again. */
  async function load(): Promise<void> {
    if (descriptors.value) return
    first ??= refresh().finally(() => (first = null))
    await first
  }

  return { descriptors, error, load, refresh }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(useInspectorSchema, import.meta.hot))
