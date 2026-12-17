import { afterEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia, getActivePinia, setActivePinia } from 'pinia'
import App from '../App.vue'
import { setTransport } from '../bridge'

afterEach(() => setTransport(null))

describe('App', () => {
  it('mounts with Pinia installed and renders the #luz-root placeholder', () => {
    setActivePinia(undefined)
    setTransport({
      call: () => Promise.reject({ code: 'ERR_PROJECT_NOT_OPEN', message: 'no project is open' }),
      on: () => () => {},
    })
    const pinia = createPinia()

    const wrapper = mount(App, { global: { plugins: [pinia] } })

    expect(getActivePinia()).toBe(pinia)
    expect(wrapper.find('#luz-root').exists()).toBe(true)
    wrapper.unmount()
  })
})
