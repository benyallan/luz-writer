import { describe, expect, it } from 'vitest'
import { allGroups } from '../ops'
import { restoreLayout } from '../session'
import type { NodeItem, ProjectManifest } from '../../types/manifest'
import type { WorkspaceTab } from '../types'

const node = (id: string, title: string, over: Partial<NodeItem> = {}): NodeItem => ({
  id, title, slug: id, hasContent: true, excludeFromDefaultBuild: false, children: [], ...over,
})
const project = {
  tree: [node('part', 'Part', { hasContent: false, children: [node('c1', 'One'), node('c2', 'Two')] })],
  exportProfiles: [{ id: 'pdf' }],
} as unknown as ProjectManifest
const tab = (id: string, targetId: string, kind = 'node-editor', title = 'old'): WorkspaceTab =>
  ({ id, kind, targetId, title, pinned: false }) as WorkspaceTab
const group = (id: string, tabs: WorkspaceTab[], activeTabId: string | null = tabs[0]?.id ?? null) => ({
  type: 'tabGroup' as const, id, tabs, activeTabId, syncGroupId: null,
})
const split = (first: unknown, second: unknown) => ({
  type: 'split', id: 's', direction: 'vertical', sizes: [30, 70], first, second,
})

describe('restoreLayout (LW-089)', () => {
  it('gives a layout back as it was, with the chapter titles of now', () => {
    const saved = split(
      { ...group('a', [tab('t1', 'c1'), { ...tab('t2', 'c2'), pinned: true }], 't2'), syncGroupId: 'x' },
      group('b', [tab('t3', 'pdf', 'preamble-form', 'Typesetting'), tab('t4', 'project', 'export-profiles', 'Export')]),
    )
    const want = structuredClone(saved) as typeof saved & { first: { tabs: WorkspaceTab[] } }
    want.first.tabs[0]!.title = 'One'
    want.first.tabs[1]!.title = 'Two'
    expect(restoreLayout(JSON.parse(JSON.stringify(saved)), project)).toEqual(want)
  })

  it('drops a group that had only tabs of unknown kinds, but not one saved empty (LW-331)', () => {
    const kept = group('b', [tab('t2', 'c1', 'node-editor', 'One')])
    expect(restoreLayout(split(group('a', [tab('t1', 'x', 'nope')]), kept), project)).toEqual(kept)
    expect(allGroups(restoreLayout(split(group('a', []), kept), project)).map((g) => g.id)).toEqual(['a', 'b'])
  })

  it('drops tabs of chapters and profiles that are gone and of unknown kinds, and the group they leave empty', () => {
    const saved = split(
      group('a', [tab('t1', 'gone'), tab('t2', 'part'), tab('t3', 'old', 'preamble-form'), tab('t4', 'c1', 'nope')]),
      group('b', [tab('t5', 'gone'), tab('t6', 'c1'), tab('t7', 'c2')], 't5'),
    )
    expect(restoreLayout(saved, project)).toEqual(
      group('b', [tab('t6', 'c1', 'node-editor', 'One'), tab('t7', 'c2', 'node-editor', 'Two')], 't6'),
    )
  })

  it.each([
    ['nothing', undefined],
    ['junk', { type: 'split', first: 7 }],
    ['only tabs that are gone', group('tabGroup-1', [tab('t1', 'gone')])],
  ])('gives one empty group for %s', (_, saved) => {
    expect(restoreLayout(saved, project)).toEqual(group('tabGroup-1', []))
  })
})
