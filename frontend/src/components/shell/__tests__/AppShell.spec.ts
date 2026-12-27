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
  // Read from disk: Vitest stubs CSS imports (css: false), so ?raw would be empty. Parsed by the
  // DOM, so the formatting of the file does not matter.
  const style = document.createElement('style')
  style.textContent = readFileSync(resolve(import.meta.dirname, '../../../styles/theme.css'), 'utf8')
  document.head.append(style)
  const rules = [...style.sheet!.cssRules]
  style.remove()

  const DARK = '(prefers-color-scheme: dark)'
  const isMedia = (r: CSSRule): r is CSSMediaRule => 'media' in r
  const isStyle = (r: CSSRule): r is CSSStyleRule => 'selectorText' in r

  /** The custom properties of <html> with this data-theme, on a system that is dark or light. */
  function tokens(theme: string | null, systemDark: boolean): Record<string, string> {
    const html = document.createElement('html')
    if (theme) html.dataset.theme = theme
    // :root only matches the element of a document.
    document.implementation.createHTMLDocument().documentElement.replaceWith(html)
    const applied = rules.flatMap((r) => {
      if (!isMedia(r)) return [r]
      expect(r.media.mediaText).toBe(DARK)
      return systemDark ? [...r.cssRules] : []
    }).filter(isStyle).filter((r) => html.matches(r.selectorText))
    const out: Record<string, string> = {}
    // No two rules set the same token with different specificity, except :root and :root[...].
    for (const r of applied) for (const name of [...r.style]) out[name] = r.style.getPropertyValue(name).trim()
    for (const [name, value] of Object.entries(out)) out[name] = value.replace(/^var\((--[\w-]+)\)$/, (_, ref: string) => out[ref] ?? '')
    return out
  }

  const light = tokens('light', false)
  const dark = tokens('dark', false)

  it('defines the public tokens, different for light and dark', () => {
    for (const token of ['--luz-bg', '--luz-fg', '--luz-accent', '--luz-border']) {
      expect(light[token]).toMatch(/^#[0-9a-f]{6}$/)
      expect(dark[token]).toMatch(/^#[0-9a-f]{6}$/)
      expect(dark[token]).not.toBe(light[token])
    }
    expect([light['color-scheme'], dark['color-scheme']]).toEqual(['light', 'dark'])
  })

  it('follows the system without a choice, and a choice wins over it', () => {
    expect(tokens(null, false)).toEqual(light)
    expect(tokens(null, true)).toEqual(dark)
    expect(tokens('light', true)).toEqual(light)
    expect(tokens('dark', true)).toEqual(dark)
  })
})
