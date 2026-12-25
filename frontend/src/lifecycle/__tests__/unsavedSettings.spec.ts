import { afterEach, beforeEach, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport } from '../../bridge'
import { useCompositionsStore } from '../../stores/compositions'
import { useEngineConfigStore } from '../../stores/engineConfig'
import { useExportProfilesStore } from '../../stores/exportProfiles'
import { unsavedSettings } from '../unsavedSettings'

beforeEach(() => {
  setTransport({ call: () => Promise.resolve(undefined as never), on: () => () => {} })
  setActivePinia(createPinia())
})
afterEach(() => setTransport(null))

it('names each kind of settings with unsaved changes (LW-285)', () => {
  expect(unsavedSettings()).toEqual([])
  const titles = () => unsavedSettings().map((u) => u.title)
  useCompositionsStore().touch()
  expect(titles()).toEqual(['Compositions'])
  useExportProfilesStore().create()
  const engine = useEngineConfigStore()
  engine.update({ ...engine.draft })
  expect(titles()).toEqual(['Compositions', 'Export profiles', 'Typesetting defaults'])
  useCompositionsStore().revert()
  expect(titles()).toEqual(['Export profiles', 'Typesetting defaults'])
})
