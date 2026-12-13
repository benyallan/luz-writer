/// <reference types="node" />
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import AppShell from '../AppShell.vue'
import StatusBar from '../StatusBar.vue'

const slots = {
  sidebar: '<p class="s">tree</p>',
  workspace: '<p class="w">editor</p>',
  status: '<p class="st">ready</p>',
}

function setSearch(search: string): void {
  window.history.replaceState(null, '', `/${search}`)
}

afterEach(() => {
  setSearch('')
})

describe('AppShell', () => {
  it('renders the sidebar, workspace and status slots and the activity bar', () => {
    const wrapper = mount(AppShell, { slots })

    expect(wrapper.find('[data-testid="luz-activity-bar"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="luz-sidebar"] .s').text()).toBe('tree')
    expect(wrapper.find('[data-testid="luz-workspace"] .w').text()).toBe('editor')
    expect(wrapper.find('[data-testid="luz-status"] .st').text()).toBe('ready')
    wrapper.unmount()
  })

  it('hides the sidebar and the activity bar with ?companion=true', () => {
    setSearch('?companion=true')
    const wrapper = mount(AppShell, { slots })

    expect(wrapper.find('[data-testid="luz-activity-bar"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="luz-sidebar"]').exists()).toBe(false)
    expect(wrapper.find('.s').exists()).toBe(false)
    expect(wrapper.find('[data-testid="luz-workspace"] .w').exists()).toBe(true)
    expect(wrapper.find('[data-testid="luz-status"] .st').exists()).toBe(true)
    wrapper.unmount()
  })

  it('keeps the full shell for companion values other than "true"', () => {
    setSearch('?companion=false')
    const wrapper = mount(AppShell, { slots })

    expect(wrapper.find('[data-testid="luz-activity-bar"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="luz-sidebar"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('honours the companion prop over the URL', () => {
    const wrapper = mount(AppShell, { slots, props: { companion: true } })

    expect(wrapper.find('[data-testid="luz-activity-bar"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="luz-sidebar"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('toggles the side panel from the activity bar', async () => {
    const wrapper = mount(AppShell, { slots })
    const toggle = wrapper.find('[data-testid="luz-toggle-sidebar"]')

    expect(toggle.attributes('aria-pressed')).toBe('true')
    await toggle.trigger('click')
    expect(wrapper.find('[data-testid="luz-sidebar"]').exists()).toBe(false)
    expect(toggle.attributes('aria-pressed')).toBe('false')
    await toggle.trigger('click')
    expect(wrapper.find('[data-testid="luz-sidebar"]').exists()).toBe(true)
    wrapper.unmount()
  })
})

describe('StatusBar', () => {
  it('renders its default and right slots', () => {
    const wrapper = mount(StatusBar, {
      slots: { default: 'left text', right: 'right text' },
    })

    expect(wrapper.attributes('role')).toBe('status')
    expect(wrapper.find('.luz-status-bar__left').text()).toBe('left text')
    expect(wrapper.find('.luz-status-bar__right').text()).toBe('right text')
    wrapper.unmount()
  })
})

describe('theme.css', () => {
  // Read from disk: Vitest stubs CSS imports (css: false), so ?raw would be empty.
  const themeCss = readFileSync(resolve(import.meta.dirname, '../../../styles/theme.css'), 'utf8')
  const publicTokens = ['--luz-bg', '--luz-fg', '--luz-accent', '--luz-border']

  function block(selectorStart: string): string {
    const start = themeCss.indexOf(selectorStart)
    expect(start).toBeGreaterThanOrEqual(0)
    const open = themeCss.indexOf('{', start)
    const close = themeCss.indexOf('}', open)
    return themeCss.slice(open, close)
  }

  it.each([
    ['light (:root default)', ":root,\n:root[data-theme='light']"],
    ['dark (prefers-color-scheme)', ":root:not([data-theme='light'])"],
    ['dark ([data-theme])', ":root[data-theme='dark'] {"],
  ])('defines the public tokens for %s', (_name, selector) => {
    const body = block(selector)
    for (const token of publicTokens) {
      expect(body).toMatch(new RegExp(`${token}:\\s*#[0-9a-f]{6};`))
    }
  })

  it('switches to dark under prefers-color-scheme', () => {
    expect(themeCss).toContain('@media (prefers-color-scheme: dark)')
  })
})
