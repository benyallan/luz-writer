import { describe, expect, it } from 'vitest'
import { getValue, setValue } from '../storage'

const role = { namespace: 'core', key: 'role', defaultValue: 'none' }
const tone = { namespace: 'com.a.x', key: 'tone', defaultValue: 'calm' }

describe('Inspector storage', () => {
  it('keeps Core in attrs[key] and plugins in attrs.pluginData[namespace][key]', () => {
    const attrs = Object.freeze({ role: 'none', other: 1, pluginData: Object.freeze({ 'org.b.y': { tone: 'loud' } }) })
    expect(setValue(attrs, role, 'verse')).toEqual({ role: 'verse', other: 1, pluginData: { 'org.b.y': { tone: 'loud' } } })
    const next = setValue(attrs, tone, 'wild')
    expect(next).toEqual({ role: 'none', other: 1, pluginData: { 'org.b.y': { tone: 'loud' }, 'com.a.x': { tone: 'wild' } } })
    expect(getValue(next, tone)).toBe('wild')
    expect(getValue(next, role)).toBe('none')
  })

  it('shows the default when there is no value, also for a key every object has', () => {
    expect(getValue({}, role)).toBe('none')
    expect(getValue({ pluginData: { 'com.a.x': {} } }, { ...tone, key: 'constructor' })).toBe('calm')
    expect(getValue({ pluginData: null }, tone)).toBe('calm')
  })

  it('stores no default, and nothing empty', () => {
    expect(setValue({ role: 'verse', a: 1 }, role, 'none')).toEqual({ a: 1 })
    expect(setValue({ pluginData: { 'com.a.x': { tone: 'wild', b: 2 } } }, tone, 'calm')).toEqual({ pluginData: { 'com.a.x': { b: 2 } } })
    expect(setValue({ pluginData: { 'com.a.x': { tone: 'wild' }, 'org.b.y': { c: 3 } } }, tone, 'calm')).toEqual({ pluginData: { 'org.b.y': { c: 3 } } })
    expect(setValue({ pluginData: { 'com.a.x': { tone: 'wild' } } }, tone, 'calm')).toEqual({})
  })
})
