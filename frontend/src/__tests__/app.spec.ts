import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia, getActivePinia, setActivePinia } from 'pinia'
import App from '../App.vue'

describe('App', () => {
  it('mounts with Pinia installed and renders the #luz-root placeholder', () => {
    setActivePinia(undefined)
    const pinia = createPinia()

    const wrapper = mount(App, { global: { plugins: [pinia] } })

    expect(getActivePinia()).toBe(pinia)
    expect(wrapper.find('#luz-root').exists()).toBe(true)
    wrapper.unmount()
  })
})
