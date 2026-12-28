import { afterEach, beforeEach, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport } from '../../bridge'
import { useCompositionsStore } from '../../stores/compositions'
import { useEngineConfigStore } from '../../stores/engineConfig'
import { useExportProfilesStore } from '../../stores/exportProfiles'
import { settingsSaved, unsavedSettings } from '../unsavedSettings'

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

it('waits for every running settings save, and only for those (LW-289)', async () => {
  const stores = [useCompositionsStore(), useExportProfilesStore(), useEngineConfigStore()]
  await settingsSaved()
  for (const s of stores) s.saving = true
  let done = false
  void settingsSaved().then(() => { done = true })
  for (const s of stores) {
    await Promise.resolve()
    expect(done).toBe(false)
    s.saving = false
  }
  await Promise.resolve()
  expect(done).toBe(true)
})
