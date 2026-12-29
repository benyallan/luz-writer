import { describe, expect, it } from 'vitest'
import App from '../../App.vue'
import { readWindowContext } from '../../bridge'
import { rootComponent } from '../bootstrap'
import CompanionApp from '../CompanionApp.vue'

describe('rootComponent (LW-104)', () => {
  it('is the companion page with ?companion=true and a window id', () => {
    expect(rootComponent('?companion=true&windowId=w1&token=t')).toBe(CompanionApp)
  })

  it.each(['', '?companion=true', '?companion=true&windowId=&token=t', '?windowId=w1', '?companion=1&windowId=w1'])(
    'is the main window for %j',
    (search) => {
      expect(rootComponent(search)).toBe(App)
      expect(readWindowContext(search)).toEqual({ companion: false, windowId: 'main', token: '' })
    },
  )
})
