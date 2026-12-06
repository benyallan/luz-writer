import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'

describe('frontend toolchain', () => {
  it('mounts a Vue component in the jsdom environment', () => {
    const Hello = defineComponent({
      props: { name: { type: String, required: true } },
      setup: (props) => () => h('p', `Hello, ${props.name}`),
    })

    const wrapper = mount(Hello, { props: { name: 'Luz' } })

    expect(wrapper.text()).toBe('Hello, Luz')
  })
})
